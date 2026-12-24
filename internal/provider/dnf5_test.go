package provider

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/lnxgrm/lur/internal/execx"
	"github.com/lnxgrm/lur/internal/manifest"
)

func TestDNF5CaptureAndFiltersRPMNewRPMSave(t *testing.T) {
	reposDir := t.TempDir()
	// Active custom repo file
	if err := os.WriteFile(filepath.Join(reposDir, "antigravity.repo"), []byte("[antigravity-rpm]\nname=Antigravity\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// .rpmnew and .rpmsave files must be ignored even if they contain matching sections
	if err := os.WriteFile(filepath.Join(reposDir, "antigravity.repo.rpmsave"), []byte("[antigravity-rpm]\nname=Old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(reposDir, "google-chrome.repo.rpmnew"), []byte("[google-chrome]\nname=New\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	mock := execx.NewMockRunner()
	mock.Paths["dnf5"] = "/usr/bin/dnf5"
	mock.Handler = func(_ context.Context, spec execx.CmdSpec) (execx.CmdResult, error) {
		switch {
		case len(spec.Args) >= 2 && spec.Args[0] == "repoquery":
			return execx.CmdResult{Stdout: "vim\ngit\ngit\nhtop\n"}, nil
		case len(spec.Args) >= 2 && spec.Args[0] == "copr":
			return execx.CmdResult{Stdout: "copr.fedorainfracloud.org/codifryed/CoolerControl\ncopr.fedorainfracloud.org/fluhus/gnome-googledrive\n"}, nil
		case len(spec.Args) >= 2 && spec.Args[0] == "repo":
			return execx.CmdResult{Stdout: `repo id                                                 repo name
antigravity-rpm                                         Antigravity RPM Repository
copr:copr.fedorainfracloud.org:codifryed:CoolerControl  Copr repo
fedora                                                  Fedora 45 - x86_64
fedora-cisco-openh264                                   Fedora 45 openh264
rpmfusion-free                                          RPM Fusion Free
rpmfusion-free-updates                                  RPM Fusion Free Updates
updates                                                 Fedora 45 - Updates
`}, nil
		default:
			return execx.CmdResult{}, nil
		}
	}

	p := NewDNF5Provider(mock)
	p.reposDir = reposDir

	pm, artifacts, err := p.Capture(context.Background())
	if err != nil {
		t.Fatalf("Capture failed: %v", err)
	}
	if !slices.Equal(pm.UserInstalled, []string{"git", "htop", "vim"}) {
		t.Errorf("unexpected packages: %v", pm.UserInstalled)
	}
	if len(pm.CoprRepos) != 2 {
		t.Errorf("expected 2 copr repos, got %v", pm.CoprRepos)
	}
	if !pm.RPMFusion.Free || pm.RPMFusion.NonFree {
		t.Errorf("unexpected rpmfusion state: %+v", pm.RPMFusion)
	}
	if len(pm.CustomRepos) != 1 || pm.CustomRepos[0].Filename != "antigravity.repo" {
		t.Errorf("expected only antigravity.repo, got %+v", pm.CustomRepos)
	}
	if len(artifacts) != 1 || artifacts[0].Filename != "antigravity.repo" {
		t.Errorf("unexpected repo artifacts: %+v", artifacts)
	}
}

func TestDNF5PlanRestore(t *testing.T) {
	reposDir := t.TempDir()
	mock := execx.NewMockRunner()
	mock.Handler = func(_ context.Context, spec execx.CmdSpec) (execx.CmdResult, error) {
		switch spec.Args[0] {
		case "repoquery":
			return execx.CmdResult{Stdout: "git\n"}, nil
		case "copr":
			return execx.CmdResult{Stdout: ""}, nil
		case "repo":
			return execx.CmdResult{Stdout: "repo id   repo name\nfedora    Fedora\n"}, nil
		default:
			return execx.CmdResult{}, nil
		}
	}

	p := NewDNF5Provider(mock)
	p.reposDir = reposDir

	delta, err := p.PlanRestore(context.Background(), &manifest.PackageManifest{
		Provider:      "dnf5",
		UserInstalled: []string{"git", "neovim"},
		CoprRepos:     []string{"copr.fedorainfracloud.org/codifryed/CoolerControl"},
		RPMFusion:     manifest.RPMFusionConfig{Free: true, NonFree: true},
		CustomRepos:   []manifest.CustomRepoRef{{Filename: "antigravity.repo"}},
	})
	if err != nil {
		t.Fatalf("PlanRestore failed: %v", err)
	}
	if !delta.InstallRPMFusionFree || !delta.InstallRPMFusionNonFree {
		t.Errorf("expected RPM Fusion flags true, got %+v", delta)
	}
	if !slices.Equal(delta.MissingPackages, []string{"neovim"}) {
		t.Errorf("expected missing [neovim], got %v", delta.MissingPackages)
	}
	if len(delta.MissingCoprRepos) != 1 || len(delta.MissingCustomRepos) != 1 {
		t.Errorf("expected missing copr and custom repo, got %+v", delta)
	}
}

func TestDNF5ApplyRestoreRunsUpgradeRefresh(t *testing.T) {
	reposDir := t.TempDir()
	mock := execx.NewMockRunner()

	p := NewDNF5Provider(mock)
	p.reposDir = reposDir

	repoContent := []byte("[custom]\nname=Custom\n")
	warnings := p.ApplyRestore(context.Background(), PackageDelta{
		MissingCoprRepos:   []string{"copr.fedorainfracloud.org/fluhus/gnome-googledrive"},
		MissingCustomRepos: []manifest.CustomRepoRef{{Filename: "custom.repo", SHA256: manifest.SHA256Hex(repoContent)}},
		MissingPackages:    []string{"neovim"},
	}, map[string][]byte{"custom.repo": repoContent})
	if len(warnings) != 0 {
		t.Fatalf("unexpected warnings: %v", warnings)
	}

	if len(mock.Calls) != 4 {
		t.Fatalf("expected 4 runner calls (copr, tee, install, upgrade), got %d: %+v", len(mock.Calls), mock.Calls)
	}
	if mock.Calls[0].Spec.Name != "dnf5" || !slices.Equal(mock.Calls[0].Spec.Args, []string{"copr", "enable", "-y", "copr.fedorainfracloud.org/fluhus/gnome-googledrive"}) {
		t.Errorf("unexpected call[0]: %+v", mock.Calls[0].Spec)
	}
	if mock.Calls[1].Spec.Name != "tee" || !mock.Calls[1].Spec.Sudo {
		t.Errorf("unexpected call[1]: %+v", mock.Calls[1].Spec)
	}
	if mock.Calls[2].Spec.Name != "dnf5" || !slices.Equal(mock.Calls[2].Spec.Args, []string{"install", "-y", "--skip-unavailable", "neovim"}) || !mock.Calls[2].Spec.Sudo {
		t.Errorf("unexpected call[2]: %+v", mock.Calls[2].Spec)
	}
	last := mock.Calls[3].Spec
	if last.Name != "dnf5" || !slices.Equal(last.Args, []string{"upgrade", "-y", "--refresh"}) || !last.Sudo {
		t.Errorf("expected final call to be sudo dnf5 upgrade -y --refresh, got %+v", last)
	}
}
