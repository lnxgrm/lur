package provider

import (
	"context"
	"testing"

	"github.com/lnxgrm/lur/internal/execx"
	"github.com/lnxgrm/lur/internal/manifest"
)

func TestFlatpakCaptureAndPlan(t *testing.T) {
	mock := execx.NewMockRunner()
	mock.Paths["flatpak"] = "/usr/bin/flatpak"
	mock.Handler = func(_ context.Context, spec execx.CmdSpec) (execx.CmdResult, error) {
		switch spec.Args[0] {
		case "remotes":
			return execx.CmdResult{Stdout: `Name    URL                                    Options
fedora  oci+https://registry.fedoraproject.org system,oci
flathub https://dl.flathub.org/repo/           system,filtered
`}, nil
		case "list":
			return execx.CmdResult{Stdout: "com.vscodium.codium\tflathub\tsystem\ncom.github.tchx84.Flatseal\tfedora\tsystem\n"}, nil
		default:
			return execx.CmdResult{}, nil
		}
	}

	p := NewFlatpakProvider(mock)
	fm, err := p.Capture(context.Background())
	if err != nil {
		t.Fatalf("Capture failed: %v", err)
	}
	if len(fm.Remotes) != 2 {
		t.Fatalf("expected 2 remotes, got %d", len(fm.Remotes))
	}
	if !fm.Remotes[0].OCI || !fm.Remotes[1].Filtered {
		t.Errorf("unexpected remote flags: %+v", fm.Remotes)
	}
	if len(fm.Apps) != 2 || fm.Apps[0].ID != "com.github.tchx84.Flatseal" {
		t.Errorf("unexpected apps: %+v", fm.Apps)
	}

	// Plan against an empty target with only filtered flathub
	targetMock := execx.NewMockRunner()
	targetMock.Handler = func(_ context.Context, spec execx.CmdSpec) (execx.CmdResult, error) {
		switch spec.Args[0] {
		case "remotes":
			return execx.CmdResult{Stdout: "flathub https://dl.flathub.org/repo/ system,filtered\n"}, nil
		default:
			return execx.CmdResult{}, nil
		}
	}
	tp := NewFlatpakProvider(targetMock)
	src := &manifest.FlatpakManifest{
		Remotes: []manifest.FlatpakRemote{
			{Name: "fedora", URL: "oci+https://registry.fedoraproject.org", Installation: "system", OCI: true},
			{Name: "flathub", URL: "https://dl.flathub.org/repo/", Installation: "system", Filtered: false},
			{Name: "flathub-beta", URL: "https://flathub.org/beta-repo/", Installation: "user"},
		},
		Apps: []manifest.FlatpakApp{
			{ID: "com.vscodium.codium", Origin: "flathub", Installation: "system"},
		},
	}
	delta, err := tp.PlanRestore(context.Background(), src)
	if err != nil {
		t.Fatalf("PlanRestore failed: %v", err)
	}
	if len(delta.MissingRemotes) != 1 || delta.MissingRemotes[0].Name != "flathub-beta" {
		t.Errorf("expected flathub-beta missing (and OCI skipped), got %+v", delta.MissingRemotes)
	}
	if len(delta.UnfilterNames) != 1 || delta.UnfilterNames[0].Name != "flathub" {
		t.Errorf("expected flathub in UnfilterNames, got %+v", delta.UnfilterNames)
	}
	if len(delta.MissingApps) != 1 {
		t.Errorf("expected 1 missing app, got %+v", delta.MissingApps)
	}
}
