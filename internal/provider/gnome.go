package provider

import (
	"bytes"
	"context"
	"fmt"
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

// ApplyRestore loads dconf settings and re-enables user GNOME Shell extensions.
func (g *GNOMEProvider) ApplyRestore(ctx context.Context, _ string, src *manifest.DesktopManifest, dconfData []byte) []string {
	var warnings []string
	if src == nil || src.GNOME == nil {
		return warnings
	}

	if len(dconfData) > 0 {
		if _, err := g.runner.Run(ctx, execx.CmdSpec{
			Name:  "dconf",
			Args:  []string{"load", "/"},
			Stdin: bytes.NewReader(dconfData),
		}); err != nil {
			warnings = append(warnings, fmt.Sprintf("dconf load failed: %v", err))
		}
	}

	if len(src.GNOME.EnabledExtensions) > 0 {
		if _, err := g.runner.LookPath("gnome-extensions"); err == nil {
			for _, ext := range src.GNOME.EnabledExtensions {
				if _, err := g.runner.Run(ctx, execx.CmdSpec{
					Name: "gnome-extensions",
					Args: []string{"enable", ext},
				}); err != nil {
					warnings = append(warnings, fmt.Sprintf("could not enable GNOME extension %s: %v", ext, err))
				}
			}
		} else {
			warnings = append(warnings, "gnome-extensions CLI not found; skipped re-enabling extensions")
		}
	}

	return warnings
}
