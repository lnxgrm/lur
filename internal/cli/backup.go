package cli

import (
	"errors"
	"fmt"
	"os"
	"os/user"
	"time"

	"github.com/spf13/cobra"

	"github.com/lnxgrm/lur/internal/config"
	"github.com/lnxgrm/lur/internal/engine"
	"github.com/lnxgrm/lur/internal/execx"
	"github.com/lnxgrm/lur/internal/manifest"
	"github.com/lnxgrm/lur/internal/provider"
	"github.com/lnxgrm/lur/internal/target"
)

func newBackupCmd(runner execx.Runner, opts *rootOptions) *cobra.Command {
	var (
		noPrune    bool
		targetName string
	)

	cmd := &cobra.Command{
		Use:   "backup",
		Short: "Capture system/program manifest and back up userdata into configured target(s)",
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			out := cmd.OutOrStdout()

			cfgPath, err := resolveConfigPath(opts.ConfigPath)
			if err != nil {
				return err
			}
			cfg, exists, err := loadConfigOptional(cfgPath)
			if err != nil {
				return err
			}
			if !exists && opts.RepoURI == "" && os.Getenv("RESTIC_REPOSITORY") == "" {
				return fmt.Errorf("config not found at %s (run 'lur init --repo <uri>' or 'lur target add ...' first)", cfgPath)
			}

			var targets []config.NamedTarget
			if opts.RepoURI != "" {
				targets = []config.NamedTarget{
					{
						Name: "cli",
						Target: config.TargetConfig{
							Type:    config.TargetLocal,
							Profile: config.ProfileFull,
							URI:     opts.RepoURI,
						},
					},
				}
			} else {
				targets, err = cfg.ResolveBackupTargets(targetName)
				if err != nil {
					return err
				}
			}

			homeDir, err := currentHomeDir()
			if err != nil {
				return err
			}
			hostname, _ := os.Hostname()
			username := os.Getenv("USER")
			if username == "" {
				if u, err := user.Current(); err == nil {
					username = u.Username
				}
			}

			osInfo := provider.DetectOS()
			de := provider.DetectDesktopEnv()
			reg := provider.DefaultRegistry(runner)

			baseManifest := &manifest.Manifest{
				SchemaVersion: manifest.SchemaVersion,
				CreatedAt:     time.Now().UTC(),
				Hostname:      hostname,
				Username:      username,
				HomeDir:       homeDir,
				OS:            osInfo,
				DesktopEnv:    de,
			}
			var artifacts manifest.StageArtifacts

			if cfg.Backup.Modules.Packages {
				if pkgProv := reg.ActivePackageProvider(ctx); pkgProv != nil {
					pm, repoArtifacts, capErr := pkgProv.Capture(ctx)
					if capErr != nil {
						fmt.Fprintf(cmd.ErrOrStderr(), "[WARN] package capture failed: %v\n", capErr)
					} else {
						baseManifest.Packages = pm
						artifacts.RepoFiles = append(artifacts.RepoFiles, repoArtifacts...)
						fmt.Fprintf(out, "Captured %d user-installed package(s) via %s\n", len(pm.UserInstalled), pm.Provider)
					}
				}
			}

			if cfg.Backup.Modules.Flatpak {
				for _, ap := range reg.Apps {
					if ap.Detect(ctx) {
						fm, capErr := ap.Capture(ctx)
						if capErr != nil {
							fmt.Fprintf(cmd.ErrOrStderr(), "[WARN] flatpak capture failed: %v\n", capErr)
						} else {
							baseManifest.Flatpak = fm
							fmt.Fprintf(out, "Captured %d Flatpak app(s) and %d remote(s)\n", len(fm.Apps), len(fm.Remotes))
						}
						break
					}
				}
			}

			if cfg.Backup.Modules.Desktop {
				dm := &manifest.DesktopManifest{}
				for _, dp := range reg.Desktops {
					if dp.Detect(ctx, homeDir) {
						dconfBytes, capErr := dp.Capture(ctx, homeDir, dm)
						if capErr != nil {
							fmt.Fprintf(cmd.ErrOrStderr(), "[WARN] %s desktop capture failed: %v\n", dp.ID(), capErr)
						} else if len(dconfBytes) > 0 {
							artifacts.DconfDump = dconfBytes
						}
					}
				}
				if dm.GNOME != nil || dm.KDE != nil {
					baseManifest.Desktop = dm
				}
			}

			if cfg.Backup.Modules.SystemdUser && reg.SystemdUser != nil && reg.SystemdUser.Detect(ctx) {
				sm, capErr := reg.SystemdUser.Capture(ctx, homeDir)
				if capErr != nil {
					fmt.Fprintf(cmd.ErrOrStderr(), "[WARN] systemd-user capture failed: %v\n", capErr)
				} else if sm != nil {
					baseManifest.SystemdUser = sm
				}
			}

			stagingDir := manifest.DefaultStagingDir(homeDir)
			failures := 0

			for _, nt := range targets {
				fmt.Fprintf(out, "\n==> Target %q (type=%s, profile=%s, dest=%s)\n",
					nt.Name, nt.Target.Type, nt.Target.EffectiveProfile(), target.DestinationLabel(nt))

				rt, err := target.ResolveRuntime(ctx, runner, cfg, nt, true)
				if err != nil {
					fmt.Fprintf(cmd.ErrOrStderr(), "[FAIL] target %q runtime error: %v\n", nt.Name, err)
					failures++
					continue
				}
				eng, err := newEngineForRuntime(ctx, runner, rt)
				if err != nil {
					fmt.Fprintf(cmd.ErrOrStderr(), "[FAIL] target %q dependency check: %v\n", nt.Name, err)
					failures++
					continue
				}

				mCopy := *baseManifest
				mCopy.TargetName = nt.Name
				mCopy.Profile = rt.Profile
				if err := manifest.WriteStaging(stagingDir, &mCopy, artifacts); err != nil {
					fmt.Fprintf(cmd.ErrOrStderr(), "[FAIL] target %q manifest staging: %v\n", nt.Name, err)
					failures++
					continue
				}

				paths := config.ResolveTargetBackupPaths(homeDir, cfg, nt.Target, stagingDir)
				excludes := config.BuildTargetExcludePatterns(homeDir, cfg, nt.Target)
				tags := []string{
					"lur",
					fmt.Sprintf("lur:schema=%d", manifest.SchemaVersion),
					"lur:host=" + hostname,
					"lur:distro=" + osInfo.ID,
					"lur:home=" + homeDir,
					"lur:target=" + nt.Name,
					"lur:profile=" + rt.Profile,
				}

				sum, err := eng.Backup(ctx, engine.BackupOpts{
					Paths:            paths,
					ExcludePatterns:  excludes,
					ExcludeCaches:    cfg.Backup.ExcludeCaches,
					ExcludeIfPresent: ".nobackup",
					Tags:             tags,
					DryRun:           opts.DryRun,
				})
				if err != nil {
					fmt.Fprintf(cmd.ErrOrStderr(), "[FAIL] target %q backup failed: %v\n", nt.Name, err)
					failures++
					continue
				}

				if opts.DryRun {
					fmt.Fprintf(out, "[dry-run] Target %q would process %d file(s) (%d bytes)\n",
						nt.Name, sum.TotalFilesProcessed, sum.TotalBytesProcessed)
					continue
				}
				fmt.Fprintf(out, "[OK] Target %q backup completed: snapshot=%s new=%d changed=%d unmodified=%d data_added=%d bytes\n",
					nt.Name, sum.SnapshotID, sum.FilesNew, sum.FilesChanged, sum.FilesUnmodified, sum.DataAdded)

				if cfg.Retention.Enabled && !noPrune {
					fRes, fErr := eng.Forget(ctx, engine.RetentionPolicy{
						KeepDaily:   cfg.Retention.KeepDaily,
						KeepWeekly:  cfg.Retention.KeepWeekly,
						KeepMonthly: cfg.Retention.KeepMonthly,
						Prune:       cfg.Retention.Prune,
						DryRun:      opts.DryRun,
					})
					if fErr != nil {
						fmt.Fprintf(cmd.ErrOrStderr(), "[WARN] target %q retention forget/prune failed: %v\n", nt.Name, fErr)
					} else if opts.Verbose || fRes.RemovedSnapshots > 0 {
						fmt.Fprintf(out, "Retention applied on %q: removed %d snapshot(s)\n", nt.Name, fRes.RemovedSnapshots)
					}
				}
			}

			if len(targets) > 1 {
				fmt.Fprintf(out, "\nBackup summary: %d succeeded, %d failed\n", len(targets)-failures, failures)
			}
			if failures > 0 {
				return errors.New("one or more backup targets failed")
			}
			return nil
		},
	}

	cmd.Flags().BoolVar(&noPrune, "no-prune", false, "Skip configured retention forget/prune after backup")
	cmd.Flags().StringVar(&targetName, "target", "", "Back up only the named target (default: all enabled targets)")
	return cmd
}
