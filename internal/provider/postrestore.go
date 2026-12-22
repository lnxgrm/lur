package provider

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/lnxgrm/lur/internal/execx"
)

// SecretPermissionsHook enforces strict permissions on ~/.ssh and ~/.gnupg after restore.
type SecretPermissionsHook struct{}

// NewSecretPermissionsHook returns a SecretPermissionsHook.
func NewSecretPermissionsHook() *SecretPermissionsHook {
	return &SecretPermissionsHook{}
}

// Name returns the hook identifier.
func (h *SecretPermissionsHook) Name() string {
	return "secret-permissions"
}

// Run adjusts permissions for ~/.ssh and ~/.gnupg inside homeDir.
func (h *SecretPermissionsHook) Run(_ context.Context, homeDir string) []string {
	var warnings []string
	if err := FixSSHPermissions(filepath.Join(homeDir, ".ssh")); err != nil {
		warnings = append(warnings, err.Error())
	}
	if err := FixGnuPGPermissions(filepath.Join(homeDir, ".gnupg")); err != nil {
		warnings = append(warnings, err.Error())
	}
	return warnings
}

// FixSSHPermissions enforces 0700 on ~/.ssh, 0644 on *.pub and known_hosts*, and 0600 on private files.
func FixSSHPermissions(sshDir string) error {
	info, err := os.Lstat(sshDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("stat %s: %w", sshDir, err)
	}
	if !info.IsDir() {
		return nil
	}
	if err := os.Chmod(sshDir, 0o700); err != nil {
		return fmt.Errorf("chmod 0700 %s: %w", sshDir, err)
	}

	return filepath.WalkDir(sshDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if path == sshDir {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		if d.IsDir() {
			return os.Chmod(path, 0o700)
		}
		name := d.Name()
		if strings.HasSuffix(name, ".pub") || name == "known_hosts" || name == "known_hosts.old" {
			return os.Chmod(path, 0o644)
		}
		return os.Chmod(path, 0o600)
	})
}

// FixGnuPGPermissions enforces 0700 on directories and 0600 on regular files inside ~/.gnupg.
func FixGnuPGPermissions(gnupgDir string) error {
	info, err := os.Lstat(gnupgDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("stat %s: %w", gnupgDir, err)
	}
	if !info.IsDir() {
		return nil
	}
	if err := os.Chmod(gnupgDir, 0o700); err != nil {
		return fmt.Errorf("chmod 0700 %s: %w", gnupgDir, err)
	}

	return filepath.WalkDir(gnupgDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if path == gnupgDir {
			return nil
		}
		t := d.Type()
		if t&os.ModeSymlink != 0 || t&os.ModeSocket != 0 || t&os.ModeNamedPipe != 0 {
			return nil
		}
		if d.IsDir() {
			return os.Chmod(path, 0o700)
		}
		return os.Chmod(path, 0o600)
	})
}

// SELinuxRestoreconHook runs restorecon -R on restored home directories on Fedora/SELinux hosts.
type SELinuxRestoreconHook struct {
	runner         execx.Runner
	selinuxEnforce string
}

// NewSELinuxRestoreconHook returns a SELinuxRestoreconHook.
func NewSELinuxRestoreconHook(runner execx.Runner) *SELinuxRestoreconHook {
	return &SELinuxRestoreconHook{
		runner:         runner,
		selinuxEnforce: "/sys/fs/selinux/enforce",
	}
}

// Name returns the hook identifier.
func (h *SELinuxRestoreconHook) Name() string {
	return "selinux-restorecon"
}

// Run runs restorecon -R on homeDir when SELinux is active and restorecon is installed.
func (h *SELinuxRestoreconHook) Run(ctx context.Context, homeDir string) []string {
	if _, err := os.Stat(h.selinuxEnforce); err != nil {
		return nil
	}
	if _, err := h.runner.LookPath("restorecon"); err != nil {
		return nil
	}
	if _, err := h.runner.Run(ctx, execx.CmdSpec{
		Name: "restorecon",
		Args: []string{"-R", homeDir},
	}); err != nil {
		return []string{fmt.Sprintf("restorecon -R %s returned warning: %v", homeDir, err)}
	}
	return nil
}
