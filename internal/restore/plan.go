package restore

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"github.com/lnxgrm/lur/internal/engine"
	"github.com/lnxgrm/lur/internal/manifest"
	"github.com/lnxgrm/lur/internal/provider"
)

// ModuleSelection controls which modules participate in restore.
type ModuleSelection struct {
	Packages    bool
	Flatpak     bool
	Files       bool
	Desktop     bool
	SystemdUser bool
}

// DefaultModuleSelection enables all modules.
func DefaultModuleSelection() ModuleSelection {
	return ModuleSelection{
		Packages:    true,
		Flatpak:     true,
		Files:       true,
		Desktop:     true,
		SystemdUser: true,
	}
}

// Plan holds everything computed during pre-flight inspection before mutating the target.
type Plan struct {
	Snapshot         engine.Snapshot
	SourceHome       string
	SourceTarget     string
	SourceProfile    string
	TargetHome       string
	TargetOS         manifest.OSInfo
	TargetDesktop    string
	ConflictStrategy string
	SubPaths         []string
	Modules          ModuleSelection
	Manifest         *manifest.Manifest
	DconfData        []byte
	RepoFiles        map[string][]byte
	PackageDelta     provider.PackageDelta
	FlatpakDelta     provider.FlatpakDelta
	Warnings         []string
}

// ResolveSnapshot selects the requested snapshot ("latest" or ID/short-ID prefix).
func ResolveSnapshot(snaps []engine.Snapshot, requested string) (engine.Snapshot, error) {
	if len(snaps) == 0 {
		return engine.Snapshot{}, errors.New("no lur snapshots found in repository")
	}
	if requested == "" || requested == "latest" {
		best := snaps[0]
		for _, s := range snaps[1:] {
			if s.Time.After(best.Time) {
				best = s
			}
		}
		return best, nil
	}

	var matches []engine.Snapshot
	for _, s := range snaps {
		if s.ID == requested || s.ShortID == requested || strings.HasPrefix(s.ID, requested) {
			matches = append(matches, s)
		}
	}
	if len(matches) == 0 {
		return engine.Snapshot{}, fmt.Errorf("snapshot %q not found", requested)
	}
	if len(matches) > 1 {
		return engine.Snapshot{}, fmt.Errorf("snapshot prefix %q is ambiguous (%d matches)", requested, len(matches))
	}
	return matches[0], nil
}

// ExtractTagValue returns the value after prefix (e.g., "lur:profile=") from snapshot tags.
func ExtractTagValue(snap engine.Snapshot, prefix string) string {
	for _, tag := range snap.Tags {
		if strings.HasPrefix(tag, prefix) {
			return strings.TrimPrefix(tag, prefix)
		}
	}
	return ""
}

// ValidateSubPaths validates relative paths for partial --path restore, rejecting absolute or traversal paths.
func ValidateSubPaths(paths []string) ([]string, error) {
	if len(paths) == 0 {
		return nil, nil
	}
	var out []string
	seen := make(map[string]bool)
	for _, raw := range paths {
		p := strings.TrimSpace(raw)
		if p == "" {
			continue
		}
		if filepath.IsAbs(p) {
			return nil, fmt.Errorf("invalid --path %q: must be relative to home directory", raw)
		}
		clean := filepath.Clean(p)
		if clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
			return nil, fmt.Errorf("invalid --path %q: directory traversal is not allowed", raw)
		}
		if !seen[clean] {
			seen[clean] = true
			out = append(out, clean)
		}
	}
	return out, nil
}

// ExtractSourceHome finds the original $HOME from snapshot tags (lur:home=...) or paths.
func ExtractSourceHome(snap engine.Snapshot) string {
	if h := ExtractTagValue(snap, "lur:home="); h != "" {
		return h
	}
	for _, p := range snap.Paths {
		suffix := "/" + manifest.StagingSubdir
		if strings.HasSuffix(p, suffix) {
			return strings.TrimSuffix(p, suffix)
		}
	}
	if len(snap.Paths) > 0 {
		return snap.Paths[0]
	}
	return ""
}

// LoadSnapshotManifest loads manifest.yaml and auxiliary files (dconf.ini, repos/*.repo) via DumpFile.
func LoadSnapshotManifest(ctx context.Context, eng engine.BackupEngine, snap engine.Snapshot) (*manifest.Manifest, []byte, map[string][]byte, string, error) {
	srcHome := ExtractSourceHome(snap)
	if srcHome == "" {
		return nil, nil, nil, "", fmt.Errorf("cannot determine source home directory from snapshot %s", snap.ShortID)
	}

	stagingDir := manifest.DefaultStagingDir(srcHome)
	manifestBytes, err := eng.DumpFile(ctx, snap.ID, filepath.Join(stagingDir, manifest.ManifestFile))
	if err != nil {
		return nil, nil, nil, "", fmt.Errorf("load manifest from snapshot %s: %w", snap.ShortID, err)
	}
	m, err := manifest.ParseManifest(manifestBytes)
	if err != nil {
		return nil, nil, nil, "", err
	}
	if m.HomeDir != "" {
		srcHome = m.HomeDir
	}

	var dconfData []byte
	if m.Desktop != nil && m.Desktop.GNOME != nil && m.Desktop.GNOME.DconfFile != "" {
		if b, dumpErr := eng.DumpFile(ctx, snap.ID, filepath.Join(stagingDir, m.Desktop.GNOME.DconfFile)); dumpErr == nil {
			dconfData = b
		}
	}

	repoFiles := make(map[string][]byte)
	if m.Packages != nil {
		for _, cr := range m.Packages.CustomRepos {
			name := filepath.Base(cr.Filename)
			if b, dumpErr := eng.DumpFile(ctx, snap.ID, filepath.Join(stagingDir, manifest.ReposDirName, name)); dumpErr == nil {
				repoFiles[name] = b
			}
		}
	}

	return m, dconfData, repoFiles, srcHome, nil
}

// BuildPlan creates a pre-flight RestorePlan comparing source manifest against target host.
func BuildPlan(
	ctx context.Context,
	eng engine.BackupEngine,
	reg *provider.Registry,
	snapshotID string,
	targetHome string,
	conflictStrategy string,
	mods ModuleSelection,
	subPaths []string,
) (*Plan, error) {
	validatedPaths, err := ValidateSubPaths(subPaths)
	if err != nil {
		return nil, err
	}
	snaps, err := eng.Snapshots(ctx)
	if err != nil {
		return nil, err
	}
	snap, err := ResolveSnapshot(snaps, snapshotID)
	if err != nil {
		return nil, err
	}

	m, dconfData, repoFiles, srcHome, err := LoadSnapshotManifest(ctx, eng, snap)
	if err != nil {
		return nil, err
	}

	srcTarget := m.TargetName
	if srcTarget == "" {
		srcTarget = ExtractTagValue(snap, "lur:target=")
	}
	srcProfile := m.Profile
	if srcProfile == "" {
		srcProfile = ExtractTagValue(snap, "lur:profile=")
	}

	plan := &Plan{
		Snapshot:         snap,
		SourceHome:       srcHome,
		SourceTarget:     srcTarget,
		SourceProfile:    srcProfile,
		TargetHome:       targetHome,
		TargetOS:         provider.DetectOS(),
		TargetDesktop:    provider.DetectDesktopEnv(),
		ConflictStrategy: conflictStrategy,
		SubPaths:         validatedPaths,
		Modules:          mods,
		Manifest:         m,
		DconfData:        dconfData,
		RepoFiles:        repoFiles,
	}

	if m.OS.ID != "" && plan.TargetOS.ID != "" && m.OS.ID != plan.TargetOS.ID {
		plan.Warnings = append(plan.Warnings, fmt.Sprintf("source OS (%s %s) differs from target OS (%s %s)", m.OS.ID, m.OS.VersionID, plan.TargetOS.ID, plan.TargetOS.VersionID))
	} else if m.OS.VersionID != "" && plan.TargetOS.VersionID != "" && m.OS.VersionID != plan.TargetOS.VersionID {
		plan.Warnings = append(plan.Warnings, fmt.Sprintf("OS version upgrade/difference detected (%s -> %s); package availability may vary", m.OS.VersionID, plan.TargetOS.VersionID))
	}

	if mods.Packages && m.Packages != nil {
		pkgProv := reg.FindPackageProvider(m.Packages.Provider)
		if pkgProv == nil || !pkgProv.Detect(ctx) {
			plan.Warnings = append(plan.Warnings, fmt.Sprintf("package provider %q not available on target; packages will be skipped", m.Packages.Provider))
		} else {
			delta, err := pkgProv.PlanRestore(ctx, m.Packages)
			if err != nil {
				plan.Warnings = append(plan.Warnings, fmt.Sprintf("package plan warning: %v", err))
			} else {
				plan.PackageDelta = delta
			}
		}
	}

	if mods.Flatpak && m.Flatpak != nil {
		var fp provider.AppProvider
		for _, a := range reg.Apps {
			if a.ID() == "flatpak" && a.Detect(ctx) {
				fp = a
				break
			}
		}
		if fp == nil {
			plan.Warnings = append(plan.Warnings, "flatpak CLI not available on target; flatpaks will be skipped")
		} else {
			delta, err := fp.PlanRestore(ctx, m.Flatpak)
			if err != nil {
				plan.Warnings = append(plan.Warnings, fmt.Sprintf("flatpak plan warning: %v", err))
			} else {
				plan.FlatpakDelta = delta
			}
		}
	}

	return plan, nil
}

// PrintPlan outputs a human-readable pre-flight restore summary.
func PrintPlan(w io.Writer, p *Plan) {
	short := p.Snapshot.ShortID
	if short == "" && len(p.Snapshot.ID) >= 8 {
		short = p.Snapshot.ID[:8]
	}
	_, _ = fmt.Fprintf(w, "Restore Plan (Snapshot %s from %s)\n", short, p.Snapshot.Time.Format("2006-01-02 15:04:05"))
	_, _ = fmt.Fprintf(w, "  Source: %s@%s (%s %s), home=%s",
		p.Manifest.Username, p.Manifest.Hostname, p.Manifest.OS.ID, p.Manifest.OS.VersionID, p.SourceHome)
	if p.SourceTarget != "" || p.SourceProfile != "" {
		_, _ = fmt.Fprintf(w, " [target=%s profile=%s]", p.SourceTarget, p.SourceProfile)
	}
	_, _ = fmt.Fprintln(w)
	_, _ = fmt.Fprintf(w, "  Target: %s %s, home=%s\n",
		p.TargetOS.ID, p.TargetOS.VersionID, p.TargetHome)

	if p.Modules.Packages && p.Manifest.Packages != nil {
		_, _ = fmt.Fprintf(w, "  Packages (%s): %d missing of %d user-installed",
			p.Manifest.Packages.Provider, len(p.PackageDelta.MissingPackages), len(p.Manifest.Packages.UserInstalled))
		if p.PackageDelta.InstallRPMFusionFree || p.PackageDelta.InstallRPMFusionNonFree {
			_, _ = fmt.Fprintf(w, ", RPM Fusion (free=%v, nonfree=%v)", p.PackageDelta.InstallRPMFusionFree, p.PackageDelta.InstallRPMFusionNonFree)
		}
		if len(p.PackageDelta.MissingCoprRepos) > 0 {
			_, _ = fmt.Fprintf(w, ", %d COPR repo(s)", len(p.PackageDelta.MissingCoprRepos))
		}
		_, _ = fmt.Fprintln(w)
		if len(p.PackageDelta.MissingCustomRepos) > 0 {
			var names []string
			for _, cr := range p.PackageDelta.MissingCustomRepos {
				names = append(names, cr.Filename)
			}
			_, _ = fmt.Fprintf(w, "    Custom .repo files to install in /etc/yum.repos.d/: %s\n", strings.Join(names, ", "))
		}
		if p.Manifest.Packages.Provider == "dnf5" {
			_, _ = fmt.Fprintln(w, "    Post-install upgrade: dnf5 upgrade -y --refresh")
		}
	}

	if p.Modules.Flatpak && p.Manifest.Flatpak != nil {
		_, _ = fmt.Fprintf(w, "  Flatpak: %d missing app(s), %d missing remote(s)\n",
			len(p.FlatpakDelta.MissingApps), len(p.FlatpakDelta.MissingRemotes))
	}

	if p.Modules.Files {
		if len(p.SubPaths) > 0 {
			_, _ = fmt.Fprintf(w, "  Files: restore paths [%s] to %s (conflict strategy: %s)\n", strings.Join(p.SubPaths, ", "), p.TargetHome, p.ConflictStrategy)
		} else {
			_, _ = fmt.Fprintf(w, "  Files: restore to %s (conflict strategy: %s)\n", p.TargetHome, p.ConflictStrategy)
		}
	}

	if p.Modules.Desktop && p.Manifest.Desktop != nil {
		var parts []string
		if p.Manifest.Desktop.GNOME != nil {
			parts = append(parts, fmt.Sprintf("GNOME dconf + %d extension(s)", len(p.Manifest.Desktop.GNOME.EnabledExtensions)))
		}
		if p.Manifest.Desktop.KDE != nil && p.Manifest.Desktop.KDE.Detected {
			parts = append(parts, "KDE Plasma refresh")
		}
		if len(parts) > 0 {
			_, _ = fmt.Fprintf(w, "  Desktop: %s\n", strings.Join(parts, ", "))
		}
	}

	if p.Modules.SystemdUser && p.Manifest.SystemdUser != nil && len(p.Manifest.SystemdUser.EnabledUnits) > 0 {
		_, _ = fmt.Fprintf(w, "  Systemd user units: %d unit(s) to re-enable\n", len(p.Manifest.SystemdUser.EnabledUnits))
	}

	for _, warn := range p.Warnings {
		_, _ = fmt.Fprintf(w, "  [WARN] %s\n", warn)
	}
}
