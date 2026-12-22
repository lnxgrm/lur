package schedule

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/lnxgrm/lur/internal/config"
	"github.com/lnxgrm/lur/internal/execx"
)

const (
	ServiceName       = "lur-backup.service"
	TimerName         = "lur-backup.timer"
	NotifyName        = "lur-notify-failure.service"
	UpdateServiceName = "lur-update.service"
	UpdateTimerName   = "lur-update.timer"
)

// UnitNames returns unit filenames for global or target-specific schedules.
func UnitNames(targetName string) (serviceName, timerName, notifyName string) {
	if strings.TrimSpace(targetName) == "" {
		return ServiceName, TimerName, NotifyName
	}
	return fmt.Sprintf("lur-backup-%s.service", targetName),
		fmt.Sprintf("lur-backup-%s.timer", targetName),
		NotifyName
}

// UnitPaths returns the user unit paths for service, timer, and optional failure notifier.
func UnitPaths(homeDir, targetName string) (servicePath, timerPath, notifyPath string) {
	svc, tmr, ntf := UnitNames(targetName)
	base := filepath.Join(homeDir, ".config", "systemd", "user")
	return filepath.Join(base, svc),
		filepath.Join(base, tmr),
		filepath.Join(base, ntf)
}

// RenderUnits generates systemd --user unit contents from config.
func RenderUnits(binaryPath, configPath, targetName string, cfg *config.Config) (serviceUnit, timerUnit, notifyUnit string) {
	onCal := "daily"
	randDelay := "30m"
	notify := true
	envFile := ""
	if cfg != nil {
		if strings.TrimSpace(cfg.Schedule.OnCalendar) != "" {
			onCal = cfg.Schedule.OnCalendar
		}
		if strings.TrimSpace(cfg.Schedule.RandomizedDelay) != "" {
			randDelay = cfg.Schedule.RandomizedDelay
		}
		notify = cfg.Schedule.NotifyOnFailure
		envFile = strings.TrimSpace(cfg.Repository.EnvFile)
	}

	descSuffix := ""
	execExtra := ""
	if strings.TrimSpace(targetName) != "" {
		descSuffix = " (" + targetName + ")"
		execExtra = " --target " + quoteSystemdArg(targetName)
	}

	var sb strings.Builder
	sb.WriteString("[Unit]\n")
	sb.WriteString("Description=lur (Linux Userdata Recovery) scheduled backup" + descSuffix + "\n")
	if notify {
		sb.WriteString("OnFailure=" + NotifyName + "\n")
	}
	sb.WriteString("\n[Service]\n")
	sb.WriteString("Type=oneshot\n")
	if envFile != "" {
		sb.WriteString(fmt.Sprintf("EnvironmentFile=-%s\n", envFile))
	}
	sb.WriteString(fmt.Sprintf("ExecStart=%s backup --config %s%s\n", quoteSystemdArg(binaryPath), quoteSystemdArg(configPath), execExtra))
	serviceUnit = sb.String()

	timerUnit = fmt.Sprintf(`[Unit]
Description=Schedule lur (Linux Userdata Recovery) backup%s

[Timer]
OnCalendar=%s
RandomizedDelaySec=%s
Persistent=true

[Install]
WantedBy=timers.target
`, descSuffix, onCal, randDelay)

	if notify {
		notifyUnit = `[Unit]
Description=Desktop notification on lur backup failure

[Service]
Type=oneshot
ExecStart=/bin/sh -c 'command -v notify-send >/dev/null 2>&1 && notify-send -u critical "lur backup failed" "Check: journalctl --user -u lur-backup*.service" || true'
`
	}

	return serviceUnit, timerUnit, notifyUnit
}

func quoteSystemdArg(s string) string {
	if strings.ContainsAny(s, " \t\"") {
		return `"` + strings.ReplaceAll(s, `"`, `\"`) + `"`
	}
	return s
}

// Enable writes user units and enables the timer via systemctl --user.
func Enable(ctx context.Context, runner execx.Runner, homeDir, binaryPath, configPath, targetName string, cfg *config.Config) error {
	if targetName != "" {
		if err := config.ValidateTargetName(targetName); err != nil {
			return err
		}
	}
	_, tmrName, _ := UnitNames(targetName)
	svcPath, tmrPath, ntfPath := UnitPaths(homeDir, targetName)
	svc, tmr, ntf := RenderUnits(binaryPath, configPath, targetName, cfg)
	return writeAndEnableTimer(ctx, runner, svcPath, tmrPath, ntfPath, svc, tmr, ntf, tmrName)
}

// UpdateUnitPaths returns the systemd --user unit paths for automatic self-updates.
func UpdateUnitPaths(homeDir string) (servicePath, timerPath string) {
	base := filepath.Join(homeDir, ".config", "systemd", "user")
	return filepath.Join(base, UpdateServiceName), filepath.Join(base, UpdateTimerName)
}

// RenderUpdateUnits generates lur-update.service and lur-update.timer contents.
func RenderUpdateUnits(binaryPath, configPath string, cfg *config.Config) (serviceUnit, timerUnit string) {
	onCal := "weekly"
	randDelay := "1h"
	if cfg != nil {
		if strings.TrimSpace(cfg.Update.OnCalendar) != "" {
			onCal = cfg.Update.OnCalendar
		}
		if strings.TrimSpace(cfg.Update.RandomizedDelay) != "" {
			randDelay = cfg.Update.RandomizedDelay
		}
	}

	serviceUnit = fmt.Sprintf(`[Unit]
Description=lur (Linux Userdata Recovery) automatic self-update

[Service]
Type=oneshot
ExecStart=%s update --config %s
`, quoteSystemdArg(binaryPath), quoteSystemdArg(configPath))

	timerUnit = fmt.Sprintf(`[Unit]
Description=Schedule lur automatic self-update

[Timer]
OnCalendar=%s
RandomizedDelaySec=%s
Persistent=true

[Install]
WantedBy=timers.target
`, onCal, randDelay)

	return serviceUnit, timerUnit
}

// EnableAutoUpdate writes and enables lur-update.{service,timer}.
func EnableAutoUpdate(ctx context.Context, runner execx.Runner, homeDir, binaryPath, configPath string, cfg *config.Config) error {
	svcPath, tmrPath := UpdateUnitPaths(homeDir)
	svc, tmr := RenderUpdateUnits(binaryPath, configPath, cfg)
	return writeAndEnableTimer(ctx, runner, svcPath, tmrPath, "", svc, tmr, "", UpdateTimerName)
}

// DisableAutoUpdate stops and removes lur-update.{service,timer}.
func DisableAutoUpdate(ctx context.Context, runner execx.Runner, homeDir string) error {
	svcPath, tmrPath := UpdateUnitPaths(homeDir)
	return disableAndRemoveTimer(ctx, runner, UpdateTimerName, svcPath, tmrPath, "")
}

// AutoUpdateStatus reports unit presence and systemctl status for lur-update.timer.
func AutoUpdateStatus(ctx context.Context, runner execx.Runner, homeDir string) (string, error) {
	svcPath, tmrPath := UpdateUnitPaths(homeDir)
	return timerStatus(ctx, runner, UpdateTimerName, svcPath, tmrPath)
}

func writeAndEnableTimer(
	ctx context.Context,
	runner execx.Runner,
	svcPath, tmrPath, ntfPath string,
	svc, tmr, ntf, tmrName string,
) error {
	if err := os.MkdirAll(filepath.Dir(svcPath), 0o755); err != nil {
		return fmt.Errorf("create systemd user dir: %w", err)
	}
	if err := os.WriteFile(svcPath, []byte(svc), 0o644); err != nil {
		return fmt.Errorf("write %s: %w", svcPath, err)
	}
	if err := os.WriteFile(tmrPath, []byte(tmr), 0o644); err != nil {
		return fmt.Errorf("write %s: %w", tmrPath, err)
	}
	if ntfPath != "" {
		if ntf != "" {
			if err := os.WriteFile(ntfPath, []byte(ntf), 0o644); err != nil {
				return fmt.Errorf("write %s: %w", ntfPath, err)
			}
		} else {
			_ = os.Remove(ntfPath)
		}
	}

	if _, err := runner.Run(ctx, execx.CmdSpec{
		Name: "systemctl",
		Args: []string{"--user", "daemon-reload"},
	}); err != nil {
		return fmt.Errorf("systemctl --user daemon-reload: %w", err)
	}
	if _, err := runner.Run(ctx, execx.CmdSpec{
		Name: "systemctl",
		Args: []string{"--user", "enable", "--now", tmrName},
	}); err != nil {
		return fmt.Errorf("systemctl --user enable --now %s: %w", tmrName, err)
	}
	return nil
}

// Disable stops/disables the timer and removes generated user units.
func Disable(ctx context.Context, runner execx.Runner, homeDir, targetName string) error {
	_, tmrName, _ := UnitNames(targetName)
	svcPath, tmrPath, ntfPath := UnitPaths(homeDir, targetName)
	removeNotify := ""
	if targetName == "" {
		removeNotify = ntfPath
	}
	return disableAndRemoveTimer(ctx, runner, tmrName, svcPath, tmrPath, removeNotify)
}

func disableAndRemoveTimer(ctx context.Context, runner execx.Runner, tmrName, svcPath, tmrPath, ntfPath string) error {
	_, _ = runner.Run(ctx, execx.CmdSpec{
		Name: "systemctl",
		Args: []string{"--user", "disable", "--now", tmrName},
	})
	for _, p := range []string{svcPath, tmrPath} {
		_ = os.Remove(p)
	}
	if ntfPath != "" {
		_ = os.Remove(ntfPath)
	}
	_, _ = runner.Run(ctx, execx.CmdSpec{
		Name: "systemctl",
		Args: []string{"--user", "daemon-reload"},
	})
	return nil
}

// Status returns unit file presence and systemctl --user status output if available.
func Status(ctx context.Context, runner execx.Runner, homeDir, targetName string) (string, error) {
	_, tmrName, _ := UnitNames(targetName)
	svcPath, tmrPath, _ := UnitPaths(homeDir, targetName)
	return timerStatus(ctx, runner, tmrName, svcPath, tmrPath)
}

func timerStatus(ctx context.Context, runner execx.Runner, tmrName, svcPath, tmrPath string) (string, error) {
	_, svcErr := os.Stat(svcPath)
	_, tmrErr := os.Stat(tmrPath)

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("Service unit (%s): %v\n", svcPath, svcErr == nil))
	sb.WriteString(fmt.Sprintf("Timer unit   (%s): %v\n", tmrPath, tmrErr == nil))

	if _, err := runner.LookPath("systemctl"); err == nil {
		res, statusErr := runner.Run(ctx, execx.CmdSpec{
			Name: "systemctl",
			Args: []string{"--user", "status", tmrName, "--no-pager"},
		})
		if res.Stdout != "" {
			sb.WriteString("\n" + res.Stdout)
		} else if statusErr != nil {
			sb.WriteString(fmt.Sprintf("\nsystemctl status: %v\n", statusErr))
		}
	}
	return sb.String(), nil
}
