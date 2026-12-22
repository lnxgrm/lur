package restore

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/lnxgrm/lur/internal/engine"
	"github.com/lnxgrm/lur/internal/progress"
	"github.com/lnxgrm/lur/internal/provider"
)

// ExecuteOptions controls output streams and progress reporting during restore execution.
type ExecuteOptions struct {
	DryRun   bool
	Out      io.Writer
	ErrOut   io.Writer
	LiveOut  io.Writer
	Progress *progress.Reporter
}

// Report captures final execution results and non-fatal warnings.
type Report struct {
	FileStats ApplyStats
	Warnings  []string
}

// Execute runs the ordered, idempotent restore pipeline for an approved Plan.
func Execute(ctx context.Context, eng engine.BackupEngine, reg *provider.Registry, plan *Plan, dryRun bool) (Report, error) {
	return ExecuteWithOptions(ctx, eng, reg, plan, ExecuteOptions{DryRun: dryRun})
}

// ExecuteWithOptions runs the ordered restore pipeline with numbered phase headers, live streams, and progress updates.
func ExecuteWithOptions(ctx context.Context, eng engine.BackupEngine, reg *provider.Registry, plan *Plan, opts ExecuteOptions) (Report, error) {
	var rep Report
	rep.Warnings = append(rep.Warnings, plan.Warnings...)

	if opts.DryRun {
		return rep, nil
	}

	var pkgProv provider.PackageProvider
	if plan.Modules.Packages && plan.Manifest.Packages != nil {
		if p := reg.FindPackageProvider(plan.Manifest.Packages.Provider); p != nil && p.Detect(ctx) {
			pkgProv = p
		}
	}

	var flatpakProv provider.AppProvider
	if plan.Modules.Flatpak && plan.Manifest.Flatpak != nil {
		for _, a := range reg.Apps {
			if a.ID() == "flatpak" && a.Detect(ctx) {
				flatpakProv = a
				break
			}
		}
	}

	var desktopProvs []provider.DesktopProvider
	if plan.Modules.Desktop && plan.Manifest.Desktop != nil {
		for _, dp := range reg.Desktops {
			if dp.Detect(ctx, plan.TargetHome) {
				desktopProvs = append(desktopProvs, dp)
			}
		}
	}

	hasSystemd := plan.Modules.SystemdUser && plan.Manifest.SystemdUser != nil && reg.SystemdUser != nil && reg.SystemdUser.Detect(ctx)
	hasPostHooks := plan.Modules.Files && len(reg.PostHooks) > 0

	totalSteps := 0
	if pkgProv != nil {
		totalSteps++
	}
	if flatpakProv != nil {
		totalSteps++
	}
	if plan.Modules.Files {
		totalSteps += 2 // 1) restic download to staging, 2) apply staged files to $HOME
	}
	if len(desktopProvs) > 0 {
		totalSteps++
	}
	if hasSystemd {
		totalSteps++
	}
	if hasPostHooks {
		totalSteps++
	}

	step := 0
	printPhase := func(msg string) {
		step++
		if opts.Out != nil && totalSteps > 0 {
			_, _ = fmt.Fprintf(opts.Out, "\n[%d/%d] %s\n", step, totalSteps, msg)
		}
	}

	// 1. System packages & repositories
	if pkgProv != nil {
		printPhase(fmt.Sprintf("Restoring system packages & repositories (%s)...", pkgProv.ID()))
		if oc, ok := pkgProv.(provider.OutputConfigurable); ok && opts.LiveOut != nil {
			oc.SetOutput(opts.LiveOut, opts.ErrOut)
			rep.Warnings = append(rep.Warnings, pkgProv.ApplyRestore(ctx, plan.PackageDelta, plan.RepoFiles)...)
			oc.SetOutput(nil, nil)
		} else {
			stop := opts.Progress.StartSpinner("Restoring system packages")
			rep.Warnings = append(rep.Warnings, pkgProv.ApplyRestore(ctx, plan.PackageDelta, plan.RepoFiles)...)
			stop()
		}
	}

	// 2. Flatpak remotes & apps
	if flatpakProv != nil {
		printPhase("Restoring Flatpak remotes & apps...")
		if oc, ok := flatpakProv.(provider.OutputConfigurable); ok && opts.LiveOut != nil {
			oc.SetOutput(opts.LiveOut, opts.ErrOut)
			rep.Warnings = append(rep.Warnings, flatpakProv.ApplyRestore(ctx, plan.FlatpakDelta)...)
			oc.SetOutput(nil, nil)
		} else {
			stop := opts.Progress.StartSpinner("Restoring Flatpak apps")
			rep.Warnings = append(rep.Warnings, flatpakProv.ApplyRestore(ctx, plan.FlatpakDelta)...)
			stop()
		}
	}

	// 3. User files (staging on same filesystem as TargetHome -> conflict backup -> atomic move)
	if plan.Modules.Files {
		cacheParent := filepath.Join(plan.TargetHome, ".cache", "lur")
		if err := os.MkdirAll(cacheParent, 0o700); err != nil {
			return rep, fmt.Errorf("create staging parent %s: %w", cacheParent, err)
		}
		stagingDir, err := os.MkdirTemp(cacheParent, "restore-staging-*")
		if err != nil {
			return rep, fmt.Errorf("create restore staging dir: %w", err)
		}
		defer os.RemoveAll(stagingDir)

		includes := []string{plan.SourceHome}
		if len(plan.SubPaths) > 0 {
			includes = make([]string, 0, len(plan.SubPaths))
			for _, sub := range plan.SubPaths {
				includes = append(includes, filepath.Join(plan.SourceHome, sub))
			}
		}

		printPhase("Downloading files from snapshot to staging...")
		var restoreProgress func(progress.Event)
		if opts.Progress != nil {
			restoreProgress = opts.Progress.Update
		}
		err = eng.Restore(ctx, engine.RestoreOpts{
			SnapshotID: plan.Snapshot.ID,
			TargetDir:  stagingDir,
			Includes:   includes,
			OnProgress: restoreProgress,
		})
		opts.Progress.FinishLine()
		if err != nil {
			return rep, err
		}

		printPhase(fmt.Sprintf("Applying restored files to %s (conflict=%s)...", plan.TargetHome, plan.ConflictStrategy))
		var onStageProgress func(done, total int, currentPath string)
		if opts.Progress != nil {
			startTime := time.Now()
			onStageProgress = func(done, total int, currentPath string) {
				pct := 1.0
				if total > 0 {
					pct = float64(done) / float64(total)
				}
				opts.Progress.Update(progress.Event{
					Phase:          "Applying files",
					Percent:        pct,
					FilesDone:      uint64(done),
					TotalFiles:     uint64(total),
					SecondsElapsed: uint64(time.Since(startTime).Seconds()),
					CurrentItem:    currentPath,
				})
			}
		}
		stats, err := ApplyStagedHomeWithProgress(stagingDir, plan.SourceHome, plan.TargetHome, plan.ConflictStrategy, time.Now(), onStageProgress)
		opts.Progress.FinishLine()
		if err != nil {
			return rep, fmt.Errorf("apply restored files: %w", err)
		}
		rep.FileStats = stats
	}

	// 4. Desktop settings
	if len(desktopProvs) > 0 {
		printPhase("Restoring desktop settings...")
		stop := opts.Progress.StartSpinner("Applying desktop settings")
		for _, dp := range desktopProvs {
			rep.Warnings = append(rep.Warnings, dp.ApplyRestore(ctx, plan.TargetHome, plan.Manifest.Desktop, plan.DconfData)...)
		}
		stop()
	}

	// 5. Systemd --user units
	if hasSystemd {
		printPhase("Enabling systemd --user units...")
		stop := opts.Progress.StartSpinner("Enabling user systemd units")
		rep.Warnings = append(rep.Warnings, reg.SystemdUser.ApplyRestore(ctx, plan.TargetHome, plan.Manifest.SystemdUser)...)
		stop()
	}

	// 6. Post-restore safety hooks (SSH/GPG permissions + SELinux restorecon)
	if hasPostHooks {
		printPhase("Running post-restore permission & SELinux hooks...")
		stop := opts.Progress.StartSpinner("Verifying SSH/GPG permissions & SELinux labels")
		for _, hook := range reg.PostHooks {
			rep.Warnings = append(rep.Warnings, hook.Run(ctx, plan.TargetHome)...)
		}
		stop()
	}

	return rep, nil
}
