package schedule

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/lnxgrm/lur/internal/config"
	"github.com/lnxgrm/lur/internal/execx"
)

func TestRenderUnitsAndEnableDisable(t *testing.T) {
	cfg := config.DefaultConfig("/tmp/repo")
	cfg.Repository.EnvFile = "/home/tester/.config/lur/cloud.env"
	cfg.Schedule.OnCalendar = "*-*-* 18:00:00"
	cfg.Schedule.RandomizedDelay = "15m"

	svc, tmr, ntf := RenderUnits("/home/tester/.local/bin/lur", "/home/tester/.config/lur/lur.yaml", "", cfg)
	if !strings.Contains(svc, "ExecStart=/home/tester/.local/bin/lur backup --config /home/tester/.config/lur/lur.yaml") {
		t.Errorf("unexpected service unit:\n%s", svc)
	}
	if !strings.Contains(svc, "EnvironmentFile=-/home/tester/.config/lur/cloud.env") {
		t.Errorf("expected EnvironmentFile in service unit:\n%s", svc)
	}
	if !strings.Contains(tmr, "OnCalendar=*-*-* 18:00:00") || !strings.Contains(tmr, "Persistent=true") {
		t.Errorf("unexpected timer unit:\n%s", tmr)
	}
	if !strings.Contains(ntf, "notify-send") {
		t.Errorf("expected notify-send in notify unit:\n%s", ntf)
	}

	targetSvc, _, _ := RenderUnits("/usr/bin/lur", "/etc/lur.yaml", "gdrive", cfg)
	if !strings.Contains(targetSvc, "--target gdrive") {
		t.Errorf("expected --target gdrive in target-specific unit:\n%s", targetSvc)
	}

	home := t.TempDir()
	mock := execx.NewMockRunner()
	if err := Enable(context.Background(), mock, home, "/usr/bin/lur", "/etc/lur.yaml", "nas", cfg); err != nil {
		t.Fatalf("Enable failed: %v", err)
	}
	svcPath, tmrPath, ntfPath := UnitPaths(home, "nas")
	for _, p := range []string{svcPath, tmrPath, ntfPath} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("expected unit file %s: %v", p, err)
		}
	}
	if len(mock.Calls) != 2 {
		t.Errorf("expected 2 systemctl calls, got %d", len(mock.Calls))
	}

	if err := Disable(context.Background(), mock, home, "nas"); err != nil {
		t.Fatalf("Disable failed: %v", err)
	}
	for _, p := range []string{svcPath, tmrPath} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("expected unit file %s removed", p)
		}
	}
}

func TestAutoUpdateUnits(t *testing.T) {
	cfg := config.DefaultConfig("/tmp/repo")
	cfg.Update.OnCalendar = "weekly"
	cfg.Update.RandomizedDelay = "2h"

	svc, tmr := RenderUpdateUnits("/home/tester/.local/bin/lur", "/home/tester/.config/lur/lur.yaml", cfg)
	if !strings.Contains(svc, "ExecStart=/home/tester/.local/bin/lur update --config /home/tester/.config/lur/lur.yaml") {
		t.Errorf("unexpected auto-update service unit:\n%s", svc)
	}
	if !strings.Contains(tmr, "OnCalendar=weekly") || !strings.Contains(tmr, "RandomizedDelaySec=2h") {
		t.Errorf("unexpected auto-update timer unit:\n%s", tmr)
	}

	home := t.TempDir()
	mock := execx.NewMockRunner()
	if err := EnableAutoUpdate(context.Background(), mock, home, "/usr/bin/lur", "/etc/lur.yaml", cfg); err != nil {
		t.Fatalf("EnableAutoUpdate failed: %v", err)
	}
	svcPath, tmrPath := UpdateUnitPaths(home)
	for _, p := range []string{svcPath, tmrPath} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("expected auto-update unit file %s: %v", p, err)
		}
	}

	if err := DisableAutoUpdate(context.Background(), mock, home); err != nil {
		t.Fatalf("DisableAutoUpdate failed: %v", err)
	}
	for _, p := range []string{svcPath, tmrPath} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("expected auto-update unit file %s removed", p)
		}
	}
}
