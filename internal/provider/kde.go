package provider

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/lnxgrm/lur/internal/execx"
	"github.com/lnxgrm/lur/internal/manifest"
)

var knownKDEConfigFiles = []string{
	".config/kdeglobals",
	".config/kglobalshortcutsrc",
	".config/kwinrc",
	".config/plasmarc",
	".config/plasma-org.kde.plasma.desktop-appletsrc",
	".config/kscreenlockerrc",
}

// KDEProvider detects KDE Plasma settings and refreshes KDE cache post-restore.
type KDEProvider struct {
	runner execx.Runner
}

// NewKDEProvider creates a KDEProvider backed by runner.
func NewKDEProvider(runner execx.Runner) *KDEProvider {
	return &KDEProvider{runner: runner}
}

// ID returns "kde".
func (k *KDEProvider) ID() string {
	return "kde"
}

// Detect returns true if KDE desktop is active or kdeglobals exists.
func (k *KDEProvider) Detect(_ context.Context, homeDir string) bool {
	de := strings.ToUpper(DetectDesktopEnv())
	if strings.Contains(de, "KDE") || strings.Contains(de, "PLASMA") {
		return true
	}
	_, err := os.Stat(filepath.Join(homeDir, ".config", "kdeglobals"))
	return err == nil
}

// Capture inventories present KDE Plasma configuration files (stored via $HOME backup).
func (k *KDEProvider) Capture(_ context.Context, homeDir string, dst *manifest.DesktopManifest) ([]byte, error) {
	var found []string
	for _, rel := range knownKDEConfigFiles {
		if _, err := os.Stat(filepath.Join(homeDir, rel)); err == nil {
			found = append(found, rel)
		}
	}
	dst.KDE = &manifest.KDEManifest{
		Detected:    true,
		ConfigFiles: found,
	}
	return nil, nil
}

// ApplyRestore refreshes KDE sycoca cache after files are restored.
func (k *KDEProvider) ApplyRestore(ctx context.Context, _ string, src *manifest.DesktopManifest, _ []byte) []string {
	var warnings []string
	if src == nil || src.KDE == nil || !src.KDE.Detected {
		return warnings
	}
	for _, bin := range []string{"kbuildsycoca6", "kbuildsycoca5"} {
		if _, err := k.runner.LookPath(bin); err == nil {
			if _, runErr := k.runner.Run(ctx, execx.CmdSpec{Name: bin}); runErr != nil {
				warnings = append(warnings, fmt.Sprintf("%s refresh failed: %v", bin, runErr))
			}
			break
		}
	}
	return warnings
}
