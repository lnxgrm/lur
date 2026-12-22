package restore

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/lnxgrm/lur/internal/engine"
	"github.com/lnxgrm/lur/internal/provider"
)

// Report captures final execution results and non-fatal warnings.
type Report struct {
	FileStats ApplyStats
	Warnings  []string
}

// Execute runs the ordered, idempotent restore pipeline for an approved Plan.
func Execute(ctx context.Context, eng engine.BackupEngine, reg *provider.Registry, plan *Plan, dryRun bool) (Report, error) {
	var rep Report
	rep.Warnings = append(rep.Warnings, plan.Warnings...)

	if dryRun {
		return rep, nil
	}

	// 1. System packages & repositories
	if plan.Modules.Packages && plan.Manifest.Packages != nil {
		if pkgProv := reg.FindPackageProvider(plan.Manifest.Packages.Provider); pkgProv != nil && pkgProv.Detect(ctx) {
			rep.Warnings = append(rep.Warnings, pkgProv.ApplyRestore(ctx, plan.PackageDelta, plan.RepoFiles)...)
		}
	}

	// 2. Flatpak remotes & apps
	if plan.Modules.Flatpak && plan.Manifest.Flatpak != nil {
		for _, a := range reg.Apps {
			if a.ID() == "flatpak" && a.Detect(ctx) {
				rep.Warnings = append(rep.Warnings, a.ApplyRestore(ctx, plan.FlatpakDelta)...)
				break
			}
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

		if err := eng.Restore(ctx, engine.RestoreOpts{
			SnapshotID: plan.Snapshot.ID,
			TargetDir:  stagingDir,
			Includes:   includes,
		}); err != nil {
			return rep, err
		}

		stats, err := ApplyStagedHome(stagingDir, plan.SourceHome, plan.TargetHome, plan.ConflictStrategy, time.Now())
		if err != nil {
			return rep, fmt.Errorf("apply restored files: %w", err)
		}
		rep.FileStats = stats
	}

	// 4. Desktop settings
	if plan.Modules.Desktop && plan.Manifest.Desktop != nil {
		for _, dp := range reg.Desktops {
			if dp.Detect(ctx, plan.TargetHome) {
				rep.Warnings = append(rep.Warnings, dp.ApplyRestore(ctx, plan.TargetHome, plan.Manifest.Desktop, plan.DconfData)...)
			}
		}
	}

	// 5. Systemd --user units
	if plan.Modules.SystemdUser && plan.Manifest.SystemdUser != nil && reg.SystemdUser != nil && reg.SystemdUser.Detect(ctx) {
		rep.Warnings = append(rep.Warnings, reg.SystemdUser.ApplyRestore(ctx, plan.TargetHome, plan.Manifest.SystemdUser)...)
	}

	// 6. Post-restore safety hooks (SSH/GPG permissions + SELinux restorecon)
	if plan.Modules.Files {
		for _, hook := range reg.PostHooks {
			rep.Warnings = append(rep.Warnings, hook.Run(ctx, plan.TargetHome)...)
		}
	}

	return rep, nil
}
