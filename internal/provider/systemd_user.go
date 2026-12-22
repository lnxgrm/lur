package provider

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/lnxgrm/lur/internal/execx"
	"github.com/lnxgrm/lur/internal/manifest"
)

// SystemdUser implements SystemdUserProvider for ~/.config/systemd/user units.
type SystemdUser struct {
	runner execx.Runner
}

// NewSystemdUserProvider creates a SystemdUser provider backed by runner.
func NewSystemdUserProvider(runner execx.Runner) *SystemdUser {
	return &SystemdUser{runner: runner}
}

// Detect returns true if systemctl is available.
func (s *SystemdUser) Detect(_ context.Context) bool {
	_, err := s.runner.LookPath("systemctl")
	return err == nil
}

// Capture records enabled systemd --user units whose unit files exist in ~/.config/systemd/user.
func (s *SystemdUser) Capture(ctx context.Context, homeDir string) (*manifest.SystemdUserManifest, error) {
	unitDir := filepath.Join(homeDir, ".config", "systemd", "user")
	if _, err := os.Stat(unitDir); os.IsNotExist(err) {
		return &manifest.SystemdUserManifest{}, nil
	}

	res, err := s.runner.Run(ctx, execx.CmdSpec{
		Name: "systemctl",
		Args: []string{"--user", "list-unit-files", "--state=enabled", "--no-legend", "--no-pager"},
	})
	if err != nil {
		// In headless/container environments without user dbus, return empty list instead of failing backup.
		return &manifest.SystemdUserManifest{}, nil
	}

	var enabled []string
	seen := make(map[string]bool)
	scanner := bufio.NewScanner(strings.NewReader(res.Stdout))
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 2 {
			continue
		}
		unitName := fields[0]
		if seen[unitName] {
			continue
		}
		if _, statErr := os.Stat(filepath.Join(unitDir, unitName)); statErr == nil {
			seen[unitName] = true
			enabled = append(enabled, unitName)
		}
	}
	sort.Strings(enabled)
	return &manifest.SystemdUserManifest{EnabledUnits: enabled}, nil
}

// ApplyRestore runs daemon-reload and enables restored user units present in ~/.config/systemd/user.
func (s *SystemdUser) ApplyRestore(ctx context.Context, homeDir string, src *manifest.SystemdUserManifest) []string {
	var warnings []string
	if src == nil || len(src.EnabledUnits) == 0 {
		return warnings
	}
	if _, err := s.runner.Run(ctx, execx.CmdSpec{
		Name: "systemctl",
		Args: []string{"--user", "daemon-reload"},
	}); err != nil {
		warnings = append(warnings, fmt.Sprintf("systemctl --user daemon-reload failed: %v", err))
		return warnings
	}

	unitDir := filepath.Join(homeDir, ".config", "systemd", "user")
	for _, unit := range src.EnabledUnits {
		if _, err := os.Stat(filepath.Join(unitDir, unit)); err != nil {
			warnings = append(warnings, fmt.Sprintf("user unit %s missing from %s; skipped enable", unit, unitDir))
			continue
		}
		if _, err := s.runner.Run(ctx, execx.CmdSpec{
			Name: "systemctl",
			Args: []string{"--user", "enable", unit},
		}); err != nil {
			warnings = append(warnings, fmt.Sprintf("systemctl --user enable %s failed: %v", unit, err))
		}
	}
	return warnings
}
