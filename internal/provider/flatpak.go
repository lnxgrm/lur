package provider

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/lnxgrm/lur/internal/execx"
	"github.com/lnxgrm/lur/internal/manifest"
)

// FlatpakProvider implements AppProvider for Flatpak remotes and applications.
type FlatpakProvider struct {
	runner execx.Runner
	out    io.Writer
	errOut io.Writer
}

// SetOutput configures optional streaming writers for live restore command output.
func (f *FlatpakProvider) SetOutput(stdout, stderr io.Writer) {
	f.out = stdout
	f.errOut = stderr
}

// NewFlatpakProvider creates a FlatpakProvider backed by runner.
func NewFlatpakProvider(runner execx.Runner) *FlatpakProvider {
	return &FlatpakProvider{runner: runner}
}

// ID returns "flatpak".
func (f *FlatpakProvider) ID() string {
	return "flatpak"
}

// Detect returns true if flatpak is in PATH.
func (f *FlatpakProvider) Detect(_ context.Context) bool {
	_, err := f.runner.LookPath("flatpak")
	return err == nil
}

// Capture reads configured Flatpak remotes and installed apps.
func (f *FlatpakProvider) Capture(ctx context.Context) (*manifest.FlatpakManifest, error) {
	remRes, err := f.runner.Run(ctx, execx.CmdSpec{
		Name: "flatpak",
		Args: []string{"remotes", "--columns=name,url,options"},
	})
	if err != nil {
		return nil, fmt.Errorf("flatpak remotes: %w", err)
	}
	remotes := parseFlatpakRemotes(remRes.Stdout)

	appRes, err := f.runner.Run(ctx, execx.CmdSpec{
		Name: "flatpak",
		Args: []string{"list", "--app", "--columns=application,origin,installation"},
	})
	if err != nil {
		return nil, fmt.Errorf("flatpak list apps: %w", err)
	}
	apps := parseFlatpakApps(appRes.Stdout)

	return &manifest.FlatpakManifest{
		Remotes: remotes,
		Apps:    apps,
	}, nil
}

// PlanRestore determines missing remotes, unfilter operations, and missing apps.
func (f *FlatpakProvider) PlanRestore(ctx context.Context, src *manifest.FlatpakManifest) (FlatpakDelta, error) {
	var delta FlatpakDelta
	if src == nil {
		return delta, nil
	}

	curRemotes := make(map[string]manifest.FlatpakRemote)
	if res, err := f.runner.Run(ctx, execx.CmdSpec{
		Name: "flatpak",
		Args: []string{"remotes", "--columns=name,url,options"},
	}); err == nil {
		for _, r := range parseFlatpakRemotes(res.Stdout) {
			curRemotes[remoteKey(r.Name, r.Installation)] = r
		}
	}

	for _, r := range src.Remotes {
		if r.OCI {
			continue
		}
		cur, exists := curRemotes[remoteKey(r.Name, r.Installation)]
		if !exists {
			delta.MissingRemotes = append(delta.MissingRemotes, r)
		} else if !r.Filtered && cur.Filtered {
			delta.UnfilterNames = append(delta.UnfilterNames, r)
		}
	}

	curApps := make(map[string]bool)
	if res, err := f.runner.Run(ctx, execx.CmdSpec{
		Name: "flatpak",
		Args: []string{"list", "--app", "--columns=application,origin,installation"},
	}); err == nil {
		for _, a := range parseFlatpakApps(res.Stdout) {
			curApps[appKey(a.ID, a.Installation)] = true
		}
	}

	for _, a := range src.Apps {
		if !curApps[appKey(a.ID, a.Installation)] {
			delta.MissingApps = append(delta.MissingApps, a)
		}
	}

	return delta, nil
}

// ApplyRestore adds missing remotes, adjusts filtering, and installs missing apps.
func (f *FlatpakProvider) ApplyRestore(ctx context.Context, delta FlatpakDelta) []string {
	var warnings []string

	for _, r := range delta.MissingRemotes {
		if r.URL == "" {
			continue
		}
		args := []string{"remote-add", "--if-not-exists"}
		args = append(args, installationFlag(r.Installation))
		args = append(args, r.Name, r.URL)
		if _, err := f.runner.Run(ctx, execx.CmdSpec{
			Name:   "flatpak",
			Args:   args,
			Stdout: f.out,
			Stderr: f.errOut,
		}); err != nil {
			warnings = append(warnings, fmt.Sprintf("failed to add flatpak remote %s (%s): %v", r.Name, r.Installation, err))
		}
	}

	for _, r := range delta.UnfilterNames {
		args := []string{"remote-modify", installationFlag(r.Installation), "--no-filter", r.Name}
		if _, err := f.runner.Run(ctx, execx.CmdSpec{
			Name:   "flatpak",
			Args:   args,
			Stdout: f.out,
			Stderr: f.errOut,
		}); err != nil {
			warnings = append(warnings, fmt.Sprintf("failed to remove filter on flatpak remote %s: %v", r.Name, err))
		}
	}

	type groupKey struct {
		installation string
		origin       string
	}
	grouped := make(map[groupKey][]string)
	for _, a := range delta.MissingApps {
		inst := normalizeInstallation(a.Installation)
		orig := a.Origin
		if orig == "" {
			orig = "flathub"
		}
		k := groupKey{installation: inst, origin: orig}
		grouped[k] = append(grouped[k], a.ID)
	}

	keys := make([]groupKey, 0, len(grouped))
	for k := range grouped {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].installation != keys[j].installation {
			return keys[i].installation < keys[j].installation
		}
		return keys[i].origin < keys[j].origin
	})

	for _, k := range keys {
		ids := grouped[k]
		sort.Strings(ids)
		args := []string{"install", "-y", "--noninteractive", installationFlag(k.installation), k.origin}
		args = append(args, ids...)
		if _, err := f.runner.Run(ctx, execx.CmdSpec{
			Name:   "flatpak",
			Args:   args,
			Stdout: f.out,
			Stderr: f.errOut,
		}); err != nil {
			warnings = append(warnings, fmt.Sprintf("flatpak install from %s (%s) reported errors: %v", k.origin, k.installation, err))
		}
	}

	return warnings
}

func parseFlatpakRemotes(raw string) []manifest.FlatpakRemote {
	var remotes []manifest.FlatpakRemote
	scanner := bufio.NewScanner(strings.NewReader(raw))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		if strings.EqualFold(fields[0], "Name") && strings.EqualFold(fields[1], "URL") {
			continue
		}
		r := manifest.FlatpakRemote{
			Name:         fields[0],
			URL:          fields[1],
			Installation: "system",
		}
		if len(fields) >= 3 {
			for _, opt := range strings.Split(fields[2], ",") {
				switch strings.TrimSpace(opt) {
				case "user":
					r.Installation = "user"
				case "system":
					r.Installation = "system"
				case "filtered":
					r.Filtered = true
				case "oci":
					r.OCI = true
				}
			}
		}
		remotes = append(remotes, r)
	}
	return remotes
}

func parseFlatpakApps(raw string) []manifest.FlatpakApp {
	var apps []manifest.FlatpakApp
	scanner := bufio.NewScanner(strings.NewReader(raw))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if strings.EqualFold(fields[0], "Application") {
			continue
		}
		app := manifest.FlatpakApp{
			ID:           fields[0],
			Installation: "system",
		}
		if len(fields) >= 2 {
			app.Origin = fields[1]
		}
		if len(fields) >= 3 {
			app.Installation = normalizeInstallation(fields[2])
		}
		apps = append(apps, app)
	}
	sort.Slice(apps, func(i, j int) bool {
		if apps[i].ID != apps[j].ID {
			return apps[i].ID < apps[j].ID
		}
		return apps[i].Installation < apps[j].Installation
	})
	return apps
}

func normalizeInstallation(inst string) string {
	if strings.EqualFold(strings.TrimSpace(inst), "user") {
		return "user"
	}
	return "system"
}

func installationFlag(inst string) string {
	if normalizeInstallation(inst) == "user" {
		return "--user"
	}
	return "--system"
}

func remoteKey(name, installation string) string {
	return normalizeInstallation(installation) + ":" + name
}

func appKey(id, installation string) string {
	return normalizeInstallation(installation) + ":" + id
}
