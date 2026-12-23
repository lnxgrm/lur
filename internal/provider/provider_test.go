package provider

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/lnxgrm/lur/internal/execx"
	"github.com/lnxgrm/lur/internal/manifest"
)

func TestGVariantStringListHelpers(t *testing.T) {
	if got := parseGVariantStringList(""); len(got) != 0 {
		t.Errorf("expected empty slice for empty string, got %v", got)
	}
	if got := parseGVariantStringList("@as []"); len(got) != 0 {
		t.Errorf("expected empty slice for @as [], got %v", got)
	}
	got := parseGVariantStringList("['background-logo@fedorahosted.org', 'blur-my-shell@aunetx']")
	want := []string{"background-logo@fedorahosted.org", "blur-my-shell@aunetx"}
	if !slices.Equal(got, want) {
		t.Errorf("parseGVariantStringList = %v, want %v", got, want)
	}
	if formatted := formatGVariantStringList(want); formatted != "['background-logo@fedorahosted.org', 'blur-my-shell@aunetx']" {
		t.Errorf("unexpected formatted list: %q", formatted)
	}
	if formatted := formatGVariantStringList(nil); formatted != "@as []" {
		t.Errorf("expected @as [] for nil list, got %q", formatted)
	}
}

func TestGNOMERestoreUsesForceDconfAndHandlesWaylandExtensions(t *testing.T) {
	homeDir := t.TempDir()
	restoredExtDir := filepath.Join(homeDir, ".local", "share", "gnome-shell", "extensions", "blur-my-shell@aunetx")
	if err := os.MkdirAll(restoredExtDir, 0o755); err != nil {
		t.Fatal(err)
	}

	mock := execx.NewMockRunner()
	mock.Paths["dconf"] = "/usr/bin/dconf"
	mock.Paths["gnome-extensions"] = "/usr/bin/gnome-extensions"

	var sawForceLoad bool
	var wroteExtensionsVal string

	mock.Handler = func(_ context.Context, spec execx.CmdSpec) (execx.CmdResult, error) {
		switch spec.Name {
		case "dconf":
			if len(spec.Args) >= 3 && spec.Args[0] == "load" && spec.Args[1] == "-f" && spec.Args[2] == "/" {
				sawForceLoad = true
				return execx.CmdResult{}, nil
			}
			if len(spec.Args) >= 2 && spec.Args[0] == "read" && spec.Args[1] == "/org/gnome/shell/enabled-extensions" {
				return execx.CmdResult{Stdout: "['background-logo@fedorahosted.org']\n"}, nil
			}
			if len(spec.Args) >= 3 && spec.Args[0] == "write" && spec.Args[1] == "/org/gnome/shell/enabled-extensions" {
				wroteExtensionsVal = spec.Args[2]
				return execx.CmdResult{}, nil
			}
			return execx.CmdResult{}, errors.New("unexpected dconf invocation")
		case "gnome-extensions":
			// Simulate running Wayland shell that hasn't scanned restored user extensions yet,
			// plus a truly missing extension.
			return execx.CmdResult{Stderr: "Extension does not exist"}, errors.New("exit status 2")
		default:
			return execx.CmdResult{}, nil
		}
	}

	gp := NewGNOMEProvider(mock)
	dm := &manifest.DesktopManifest{
		GNOME: &manifest.GNOMEManifest{
			DconfFile: manifest.DconfFile,
			EnabledExtensions: []string{
				"blur-my-shell@aunetx",
				"missing-ext@example.org",
			},
		},
	}

	warnings := gp.ApplyRestore(context.Background(), homeDir, dm, []byte("[org/gnome/shell]\nfavorite-apps=['org.gnome.Nautilus.desktop']\n"))
	if !sawForceLoad {
		t.Fatal("expected dconf load -f / to be invoked")
	}
	wantWritten := "['background-logo@fedorahosted.org', 'blur-my-shell@aunetx']"
	if wroteExtensionsVal != wantWritten {
		t.Errorf("dconf write enabled-extensions = %q, want %q", wroteExtensionsVal, wantWritten)
	}
	if len(warnings) != 2 {
		t.Fatalf("expected 2 warnings (1 missing extension + 1 Wayland relogin notice), got %d: %v", len(warnings), warnings)
	}
	if !strings.Contains(warnings[0], "missing-ext@example.org") || !strings.Contains(warnings[0], "not found on disk") {
		t.Errorf("expected missing-on-disk warning first, got %q", warnings[0])
	}
	if !strings.Contains(warnings[1], "blur-my-shell@aunetx") || !strings.Contains(warnings[1], "Wayland") {
		t.Errorf("expected Wayland relogin notice second, got %q", warnings[1])
	}
}
