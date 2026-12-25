package provider

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/lnxgrm/lur/internal/execx"
	"github.com/lnxgrm/lur/internal/manifest"
)

const defaultReposDir = "/etc/yum.repos.d"

// DNF5Provider implements PackageProvider for Fedora's dnf5.
type DNF5Provider struct {
	runner   execx.Runner
	reposDir string
	out      io.Writer
	errOut   io.Writer
}

// SetOutput configures optional streaming writers for live restore command output.
func (d *DNF5Provider) SetOutput(stdout, stderr io.Writer) {
	d.out = stdout
	d.errOut = stderr
}

// NewDNF5Provider creates a DNF5Provider backed by runner.
func NewDNF5Provider(runner execx.Runner) *DNF5Provider {
	return &DNF5Provider{
		runner:   runner,
		reposDir: defaultReposDir,
	}
}

// ID returns "dnf5".
func (d *DNF5Provider) ID() string {
	return "dnf5"
}

// Detect returns true if dnf5 is available in PATH.
func (d *DNF5Provider) Detect(_ context.Context) bool {
	_, err := d.runner.LookPath("dnf5")
	return err == nil
}

// Capture collects userinstalled packages, COPR repos, RPM Fusion flags, and custom .repo files.
func (d *DNF5Provider) Capture(ctx context.Context) (*manifest.PackageManifest, []manifest.RepoFileArtifact, error) {
	pkgRes, err := d.runner.Run(ctx, execx.CmdSpec{
		Name: "dnf5",
		Args: []string{"repoquery", "--userinstalled", "--qf", "%{name}\n"},
	})
	if err != nil {
		return nil, nil, fmt.Errorf("dnf5 userinstalled query: %w", err)
	}
	pkgs := parseUniqueLines(pkgRes.Stdout)

	var coprs []string
	if coprRes, coprErr := d.runner.Run(ctx, execx.CmdSpec{
		Name: "dnf5",
		Args: []string{"copr", "list"},
	}); coprErr == nil {
		coprs = parseUniqueLines(coprRes.Stdout)
	}

	repoRes, err := d.runner.Run(ctx, execx.CmdSpec{
		Name: "dnf5",
		Args: []string{"repo", "list", "--enabled"},
	})
	if err != nil {
		return nil, nil, fmt.Errorf("dnf5 enabled repo list: %w", err)
	}
	enabledIDs := parseDNF5RepoList(repoRes.Stdout)

	var rpmFusion manifest.RPMFusionConfig
	var customIDs []string
	for _, id := range enabledIDs {
		switch {
		case id == "rpmfusion-free" || id == "rpmfusion-free-updates":
			rpmFusion.Free = true
		case id == "rpmfusion-nonfree" || id == "rpmfusion-nonfree-updates":
			rpmFusion.NonFree = true
		case isBuiltinOrHandledRepoID(id):
			continue
		default:
			customIDs = append(customIDs, id)
		}
	}

	customRefs, artifacts, err := collectCustomRepoFiles(d.reposDir, customIDs)
	if err != nil {
		return nil, nil, err
	}

	pm := &manifest.PackageManifest{
		Provider:      d.ID(),
		UserInstalled: pkgs,
		CoprRepos:     coprs,
		RPMFusion:     rpmFusion,
		CustomRepos:   customRefs,
	}
	return pm, artifacts, nil
}

// PlanRestore computes missing repos, COPRs, and packages on the target Fedora system.
func (d *DNF5Provider) PlanRestore(ctx context.Context, src *manifest.PackageManifest) (PackageDelta, error) {
	var delta PackageDelta
	if src == nil {
		return delta, nil
	}

	installedSet := make(map[string]bool)
	if res, err := d.runner.Run(ctx, execx.CmdSpec{
		Name: "dnf5",
		Args: []string{"repoquery", "--installed", "--qf", "%{name}\n"},
	}); err == nil {
		for _, p := range parseUniqueLines(res.Stdout) {
			installedSet[p] = true
		}
	}
	for _, pkg := range src.UserInstalled {
		if !installedSet[pkg] {
			delta.MissingPackages = append(delta.MissingPackages, pkg)
		}
	}

	coprSet := make(map[string]bool)
	if res, err := d.runner.Run(ctx, execx.CmdSpec{
		Name: "dnf5",
		Args: []string{"copr", "list"},
	}); err == nil {
		for _, c := range parseUniqueLines(res.Stdout) {
			coprSet[c] = true
		}
	}
	for _, c := range src.CoprRepos {
		if !coprSet[c] {
			delta.MissingCoprRepos = append(delta.MissingCoprRepos, c)
		}
	}

	enabledRepoSet := make(map[string]bool)
	if res, err := d.runner.Run(ctx, execx.CmdSpec{
		Name: "dnf5",
		Args: []string{"repo", "list", "--enabled"},
	}); err == nil {
		for _, id := range parseDNF5RepoList(res.Stdout) {
			enabledRepoSet[id] = true
		}
	}
	if src.RPMFusion.Free && !enabledRepoSet["rpmfusion-free"] {
		delta.InstallRPMFusionFree = true
	}
	if src.RPMFusion.NonFree && !enabledRepoSet["rpmfusion-nonfree"] {
		delta.InstallRPMFusionNonFree = true
	}

	for _, cr := range src.CustomRepos {
		targetPath := filepath.Join(d.reposDir, filepath.Base(cr.Filename))
		if _, err := os.Stat(targetPath); err != nil {
			delta.MissingCustomRepos = append(delta.MissingCustomRepos, cr)
		}
	}

	return delta, nil
}

// ApplyRestore applies missing RPM Fusion, COPR, custom .repo files, and packages via targeted sudo.
func (d *DNF5Provider) ApplyRestore(ctx context.Context, delta PackageDelta, repoFiles map[string][]byte) []string {
	var warnings []string

	if _, isOS := d.runner.(*execx.OSRunner); isOS {
		stopSudo := execx.StartSudoKeepAlive(ctx)
		defer stopSudo()
	}

	if delta.InstallRPMFusionFree || delta.InstallRPMFusionNonFree {
		verRes, err := d.runner.Run(ctx, execx.CmdSpec{
			Name: "rpm",
			Args: []string{"-E", "%fedora"},
		})
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("could not detect Fedora release via rpm -E %%fedora: %v", err))
		} else {
			ver := strings.TrimSpace(verRes.Stdout)
			var urls []string
			if delta.InstallRPMFusionFree {
				urls = append(urls, fmt.Sprintf("https://mirrors.rpmfusion.org/free/fedora/rpmfusion-free-release-%s.noarch.rpm", ver))
			}
			if delta.InstallRPMFusionNonFree {
				urls = append(urls, fmt.Sprintf("https://mirrors.rpmfusion.org/nonfree/fedora/rpmfusion-nonfree-release-%s.noarch.rpm", ver))
			}
			args := append([]string{"install", "-y"}, urls...)
			if _, err := d.runner.Run(ctx, execx.CmdSpec{
				Name:   "dnf5",
				Args:   args,
				Stdout: d.out,
				Stderr: d.errOut,
				Sudo:   true,
			}); err != nil {
				warnings = append(warnings, fmt.Sprintf("failed to enable RPM Fusion: %v", err))
			}
		}
	}

	for _, copr := range delta.MissingCoprRepos {
		if _, err := d.runner.Run(ctx, execx.CmdSpec{
			Name:   "dnf5",
			Args:   []string{"copr", "enable", "-y", copr},
			Stdout: d.out,
			Stderr: d.errOut,
			Sudo:   true,
		}); err != nil {
			warnings = append(warnings, fmt.Sprintf("failed to enable COPR %s: %v", copr, err))
		}
	}

	for _, cr := range delta.MissingCustomRepos {
		name := filepath.Base(cr.Filename)
		content, ok := repoFiles[name]
		if !ok || len(content) == 0 {
			warnings = append(warnings, fmt.Sprintf("custom repo file %s missing from snapshot", name))
			continue
		}
		if cr.SHA256 != "" && manifest.SHA256Hex(content) != cr.SHA256 {
			warnings = append(warnings, fmt.Sprintf("checksum mismatch for custom repo %s; skipped", name))
			continue
		}
		dest := filepath.Join(d.reposDir, name)
		if _, err := d.runner.Run(ctx, execx.CmdSpec{
			Name:  "tee",
			Args:  []string{dest},
			Stdin: strings.NewReader(string(content)),
			Sudo:  true,
		}); err != nil {
			warnings = append(warnings, fmt.Sprintf("failed to write custom repo %s: %v", dest, err))
		}
	}

	if len(delta.MissingPackages) > 0 {
		args := append([]string{"install", "-y", "--skip-unavailable"}, delta.MissingPackages...)
		if _, err := d.runner.Run(ctx, execx.CmdSpec{
			Name:   "dnf5",
			Args:   args,
			Stdout: d.out,
			Stderr: d.errOut,
			Sudo:   true,
		}); err != nil {
			warnings = append(warnings, fmt.Sprintf("dnf5 package installation returned warnings/errors: %v", err))
		}
	}

	if _, err := d.runner.Run(ctx, execx.CmdSpec{
		Name:   "dnf5",
		Args:   []string{"upgrade", "-y", "--refresh"},
		Stdout: d.out,
		Stderr: d.errOut,
		Sudo:   true,
	}); err != nil {
		warnings = append(warnings, fmt.Sprintf("dnf5 upgrade --refresh returned warnings/errors: %v", err))
	}

	return warnings
}

func parseUniqueLines(raw string) []string {
	seen := make(map[string]bool)
	var out []string
	scanner := bufio.NewScanner(strings.NewReader(raw))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || seen[line] {
			continue
		}
		seen[line] = true
		out = append(out, line)
	}
	sort.Strings(out)
	return out
}

func parseDNF5RepoList(raw string) []string {
	var ids []string
	seen := make(map[string]bool)
	scanner := bufio.NewScanner(strings.NewReader(raw))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		lower := strings.ToLower(line)
		if strings.HasPrefix(lower, "repo id") || strings.HasPrefix(lower, "repository id") || strings.HasPrefix(line, "---") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		id := fields[0]
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	return ids
}

func isBuiltinOrHandledRepoID(id string) bool {
	if id == "fedora" || id == "updates" || id == "rawhide" {
		return true
	}
	for _, prefix := range []string{"fedora-", "updates-", "copr:", "rpmfusion-"} {
		if strings.HasPrefix(id, prefix) {
			return true
		}
	}
	return false
}

func collectCustomRepoFiles(reposDir string, customIDs []string) ([]manifest.CustomRepoRef, []manifest.RepoFileArtifact, error) {
	if len(customIDs) == 0 {
		return nil, nil, nil
	}
	wanted := make(map[string]bool, len(customIDs))
	for _, id := range customIDs {
		wanted[id] = true
	}

	entries, err := os.ReadDir(reposDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil, nil
		}
		return nil, nil, fmt.Errorf("read repos dir %s: %w", reposDir, err)
	}

	var refs []manifest.CustomRepoRef
	var artifacts []manifest.RepoFileArtifact
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		// Strictly require .repo suffix, ignoring .rpmnew / .rpmsave backups.
		if !strings.HasSuffix(name, ".repo") {
			continue
		}
		fullPath := filepath.Join(reposDir, name)
		content, err := os.ReadFile(fullPath)
		if err != nil {
			continue
		}
		sections := parseRepoSectionIDs(string(content))
		var matched []string
		for _, sec := range sections {
			if wanted[sec] {
				matched = append(matched, sec)
			}
		}
		if len(matched) == 0 {
			continue
		}
		refs = append(refs, manifest.CustomRepoRef{
			Filename: name,
			RepoIDs:  matched,
			SHA256:   manifest.SHA256Hex(content),
		})
		artifacts = append(artifacts, manifest.RepoFileArtifact{
			Filename: name,
			Content:  content,
		})
	}
	return refs, artifacts, nil
}

func parseRepoSectionIDs(content string) []string {
	var sections []string
	scanner := bufio.NewScanner(strings.NewReader(content))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") && len(line) > 2 {
			sections = append(sections, strings.TrimSpace(line[1:len(line)-1]))
		}
	}
	return sections
}
