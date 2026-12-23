package provider

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/lnxgrm/lur/internal/execx"
	"github.com/lnxgrm/lur/internal/manifest"
)

// GNOMEProvider captures and restores dconf settings and GNOME Shell user extensions.
type GNOMEProvider struct {
	runner execx.Runner
}

// NewGNOMEProvider creates a GNOMEProvider backed by runner.
func NewGNOMEProvider(runner execx.Runner) *GNOMEProvider {
	return &GNOMEProvider{runner: runner}
}

// ID returns "gnome".
func (g *GNOMEProvider) ID() string {
	return "gnome"
}

// Detect returns true when dconf is available and desktop is GNOME (or dconf exists on workstation).
func (g *GNOMEProvider) Detect(_ context.Context, _ string) bool {
	if _, err := g.runner.LookPath("dconf"); err != nil {
		return false
	}
	de := strings.ToUpper(DetectDesktopEnv())
	return de == "" || strings.Contains(de, "GNOME")
}

// Capture exports dconf database and GNOME Shell user extension state.
func (g *GNOMEProvider) Capture(ctx context.Context, _ string, dst *manifest.DesktopManifest) ([]byte, error) {
	res, err := g.runner.Run(ctx, execx.CmdSpec{
		Name: "dconf",
		Args: []string{"dump", "/"},
	})
	if err != nil {
		return nil, fmt.Errorf("dconf dump: %w", err)
	}

	gm := &manifest.GNOMEManifest{
		DconfFile: manifest.DconfFile,
	}

	if _, err := g.runner.LookPath("gnome-extensions"); err == nil {
		if userExt, err := g.runner.Run(ctx, execx.CmdSpec{
			Name: "gnome-extensions",
			Args: []string{"list", "--user"},
		}); err == nil {
			gm.UserExtensions = parseUniqueLines(userExt.Stdout)
		}
		if enExt, err := g.runner.Run(ctx, execx.CmdSpec{
			Name: "gnome-extensions",
			Args: []string{"list", "--enabled", "--user"},
		}); err == nil {
			gm.EnabledExtensions = parseUniqueLines(enExt.Stdout)
		}
	}

	dst.GNOME = gm
	return []byte(res.Stdout), nil
}

// ApplyRestore loads dconf settings (ignoring locked distro keys) and re-enables GNOME Shell extensions.
func (g *GNOMEProvider) ApplyRestore(ctx context.Context, homeDir string, src *manifest.DesktopManifest, dconfData []byte) []string {
	var warnings []string
	if src == nil || src.GNOME == nil {
		return warnings
	}

	if len(dconfData) > 0 {
		if _, err := g.runner.Run(ctx, execx.CmdSpec{
			Name:  "dconf",
			Args:  []string{"load", "-f", "/"},
			Stdin: bytes.NewReader(dconfData),
		}); err != nil {
			warnings = append(warnings, fmt.Sprintf("dconf load failed: %v", err))
		}
	}

	if len(src.GNOME.EnabledExtensions) > 0 {
		_, hasCLI := g.runner.LookPath("gnome-extensions")
		var pendingRelogin []string

		for _, ext := range src.GNOME.EnabledExtensions {
			if hasCLI == nil {
				_, err := g.runner.Run(ctx, execx.CmdSpec{
					Name: "gnome-extensions",
					Args: []string{"enable", ext},
				})
				if err == nil {
					continue
				}
				if extensionExistsOnDisk(homeDir, ext) {
					pendingRelogin = append(pendingRelogin, ext)
				} else {
					warnings = append(warnings, fmt.Sprintf("GNOME extension %s not found on disk (reinstall via Extension Manager): %v", ext, err))
				}
			} else if extensionExistsOnDisk(homeDir, ext) {
				pendingRelogin = append(pendingRelogin, ext)
			} else {
				warnings = append(warnings, fmt.Sprintf("gnome-extensions CLI not found and extension %s is missing on disk; skipped", ext))
			}
		}

		if len(pendingRelogin) > 0 {
			if err := ensureDconfEnabledExtensions(ctx, g.runner, pendingRelogin); err != nil {
				warnings = append(warnings, fmt.Sprintf("could not update dconf enabled-extensions: %v", err))
			}
			warnings = append(warnings, fmt.Sprintf(
				"%d GNOME extension(s) restored on disk and enabled in dconf (%s); log out and back in to activate them on Wayland",
				len(pendingRelogin),
				strings.Join(pendingRelogin, ", "),
			))
		}
	}

	return warnings
}

func extensionExistsOnDisk(homeDir, ext string) bool {
	if ext == "" {
		return false
	}
	candidates := []string{
		filepath.Join("/usr/share/gnome-shell/extensions", ext),
	}
	if homeDir != "" {
		candidates = append([]string{
			filepath.Join(homeDir, ".local", "share", "gnome-shell", "extensions", ext),
		}, candidates...)
	}
	for _, dir := range candidates {
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			return true
		}
	}
	return false
}

func ensureDconfEnabledExtensions(ctx context.Context, runner execx.Runner, want []string) error {
	var existing []string
	if res, err := runner.Run(ctx, execx.CmdSpec{
		Name: "dconf",
		Args: []string{"read", "/org/gnome/shell/enabled-extensions"},
	}); err == nil {
		existing = parseGVariantStringList(res.Stdout)
	}

	seen := make(map[string]bool, len(existing))
	merged := make([]string, 0, len(existing)+len(want))
	for _, item := range existing {
		if item != "" && !seen[item] {
			seen[item] = true
			merged = append(merged, item)
		}
	}

	added := false
	for _, ext := range want {
		if ext != "" && !seen[ext] {
			seen[ext] = true
			merged = append(merged, ext)
			added = true
		}
	}
	if !added {
		return nil
	}

	_, err := runner.Run(ctx, execx.CmdSpec{
		Name: "dconf",
		Args: []string{"write", "/org/gnome/shell/enabled-extensions", formatGVariantStringList(merged)},
	})
	return err
}

func parseGVariantStringList(raw string) []string {
	s := strings.TrimSpace(raw)
	if s == "" || s == "@as []" || s == "[]" {
		return nil
	}
	s = strings.TrimPrefix(s, "[")
	s = strings.TrimSuffix(s, "]")
	if strings.TrimSpace(s) == "" {
		return nil
	}
	var out []string
	for _, part := range strings.Split(s, ",") {
		item := strings.TrimSpace(part)
		item = strings.Trim(item, `'"`)
		if item != "" {
			out = append(out, item)
		}
	}
	return out
}

func formatGVariantStringList(items []string) string {
	if len(items) == 0 {
		return "@as []"
	}
	quoted := make([]string, 0, len(items))
	for _, item := range items {
		escaped := strings.ReplaceAll(item, "'", `\'`)
		quoted = append(quoted, "'"+escaped+"'")
	}
	return "[" + strings.Join(quoted, ", ") + "]"
}
