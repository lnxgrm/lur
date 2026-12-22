package provider

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/lnxgrm/lur/internal/execx"
)

func TestSecretPermissionsHook(t *testing.T) {
	home := t.TempDir()
	sshDir := filepath.Join(home, ".ssh")
	gnupgDir := filepath.Join(home, ".gnupg")
	if err := os.MkdirAll(sshDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(gnupgDir, 0o755); err != nil {
		t.Fatal(err)
	}

	priv := filepath.Join(sshDir, "id_ed25519")
	pub := filepath.Join(sshDir, "id_ed25519.pub")
	known := filepath.Join(sshDir, "known_hosts")
	gpgKey := filepath.Join(gnupgDir, "trustdb.gpg")

	for _, f := range []string{priv, pub, known, gpgKey} {
		if err := os.WriteFile(f, []byte("data"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	hook := NewSecretPermissionsHook()
	warnings := hook.Run(context.Background(), home)
	if len(warnings) != 0 {
		t.Fatalf("unexpected warnings: %v", warnings)
	}

	assertMode := func(path string, want os.FileMode) {
		t.Helper()
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != want {
			t.Errorf("%s perm = %04o, want %04o", path, info.Mode().Perm(), want)
		}
	}

	assertMode(sshDir, 0o700)
	assertMode(priv, 0o600)
	assertMode(pub, 0o644)
	assertMode(known, 0o644)
	assertMode(gnupgDir, 0o700)
	assertMode(gpgKey, 0o600)
}

func TestSELinuxRestoreconHookSkippedWhenInactive(t *testing.T) {
	mock := execx.NewMockRunner()
	mock.Paths["restorecon"] = "/usr/sbin/restorecon"
	hook := NewSELinuxRestoreconHook(mock)
	hook.selinuxEnforce = filepath.Join(t.TempDir(), "nonexistent")

	warnings := hook.Run(context.Background(), t.TempDir())
	if len(warnings) != 0 || len(mock.Calls) != 0 {
		t.Fatalf("expected restorecon to be skipped when SELinux inactive")
	}
}
