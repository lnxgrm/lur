package cli

import (
	"bufio"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/lnxgrm/lur/internal/config"
	"github.com/lnxgrm/lur/internal/execx"
	"github.com/lnxgrm/lur/internal/progress"
	"github.com/lnxgrm/lur/internal/provider"
	"github.com/lnxgrm/lur/internal/restore"
)

func newRestoreCmd(runner execx.Runner, opts *rootOptions) *cobra.Command {
	var (
		snapshotID string
		onlyList   []string
		skipList   []string
		subPaths   []string
		yes        bool
		conflict   string
		sel        targetSelectFlags
	)

	cmd := &cobra.Command{
		Use:   "restore",
		Short: "Inspect snapshot manifest, show a pre-flight plan, and restore system & userdata",
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			out := cmd.OutOrStdout()

			rt, cfg, err := resolveRuntimeForCommand(ctx, runner, opts, sel, true)
			if err != nil {
				return err
			}
			eng, err := newEngineForRuntime(ctx, runner, rt)
			if err != nil {
				return err
			}

			targetHome, err := currentHomeDir()
			if err != nil {
				return err
			}

			strategy := cfg.Restore.ConflictStrategy
			if conflict != "" {
				strategy = conflict
			}
			if strategy != config.ConflictBackup && strategy != config.ConflictOverwrite && strategy != config.ConflictSkip {
				return fmt.Errorf("invalid --conflict %q (expected backup, overwrite, or skip)", strategy)
			}

			mods, err := resolveModuleSelection(onlyList, skipList)
			if err != nil {
				return err
			}

			prog := progress.NewAuto(cmd.ErrOrStderr(), opts.NoProgress)
			reg := provider.DefaultRegistry(runner)
			stopPlan := prog.StartSpinner("Loading snapshot and manifest")
			plan, err := restore.BuildPlan(ctx, eng, reg, snapshotID, targetHome, strategy, mods, subPaths)
			stopPlan()
			if err != nil {
				return err
			}

			restore.PrintPlan(out, plan)

			if opts.DryRun {
				fmt.Fprintln(out, "\n[dry-run] No changes applied.")
				return nil
			}

			if !yes {
				fmt.Fprint(out, "\nProceed with restore? [y/N]: ")
				reader := bufio.NewReader(os.Stdin)
				ans, _ := reader.ReadString('\n')
				ans = strings.ToLower(strings.TrimSpace(ans))
				if ans != "y" && ans != "yes" {
					fmt.Fprintln(out, "Restore cancelled.")
					return nil
				}
			}

			liveOut := out
			if opts.NoProgress {
				liveOut = nil
			}
			rep, err := restore.ExecuteWithOptions(ctx, eng, reg, plan, restore.ExecuteOptions{
				DryRun:   false,
				Out:      out,
				ErrOut:   cmd.ErrOrStderr(),
				LiveOut:  liveOut,
				Progress: prog,
			})
			if err != nil {
				return err
			}

			fmt.Fprintf(out, "\nRestore finished: files_restored=%d conflicts_backed_up=%d skipped=%d\n",
				rep.FileStats.RestoredFiles, rep.FileStats.BackedUpFiles, rep.FileStats.SkippedFiles)
			if rep.FileStats.BackupDir != "" {
				fmt.Fprintf(out, "Pre-existing conflicting files saved to: %s\n", rep.FileStats.BackupDir)
			}
			if len(rep.Warnings) > 0 {
				fmt.Fprintln(out, "Warnings:")
				for _, w := range rep.Warnings {
					fmt.Fprintf(out, "  - %s\n", w)
				}
			}
			return nil
		},
	}

	cmd.Flags().StringVar(&snapshotID, "snapshot", "latest", "Snapshot ID or 'latest'")
	cmd.Flags().StringSliceVar(&onlyList, "only", nil, "Restore only selected modules (packages,flatpak,files,desktop,systemd)")
	cmd.Flags().StringSliceVar(&skipList, "skip", nil, "Skip selected modules (packages,flatpak,files,desktop,systemd)")
	cmd.Flags().StringSliceVar(&subPaths, "path", nil, "Restore only specific relative path(s) inside $HOME (e.g. Pictures,Videos)")
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "Skip interactive confirmation prompt")
	cmd.Flags().StringVar(&conflict, "conflict", "", "Conflict strategy: backup, overwrite, or skip")
	cmd.Flags().StringVar(&sel.TargetName, "target", "", "Restore from named target in lur.yaml")
	cmd.Flags().StringVar(&sel.SMBURI, "smb", "", "Zero-config restore from SMB URI: smb://[domain;]user@host[:port]/share[/path]")
	cmd.Flags().StringVar(&sel.GDrivePath, "gdrive", "", "Zero-config restore from Google Drive folder path (e.g. Backups/lur)")
	cmd.Flags().StringVar(&sel.GDriveClientID, "gdrive-client-id", "", "Optional Google Cloud OAuth Client ID for --gdrive")
	cmd.Flags().StringVar(&sel.GDriveClientSecret, "gdrive-client-secret", "", "Optional Google Cloud OAuth Client Secret for --gdrive")
	return cmd
}

func resolveModuleSelection(only, skip []string) (restore.ModuleSelection, error) {
	mods := restore.DefaultModuleSelection()
	if len(only) > 0 {
		mods = restore.ModuleSelection{}
		for _, item := range only {
			if err := setModuleFlag(&mods, strings.TrimSpace(item), true); err != nil {
				return mods, err
			}
		}
	}
	for _, item := range skip {
		if err := setModuleFlag(&mods, strings.TrimSpace(item), false); err != nil {
			return mods, err
		}
	}
	return mods, nil
}

func setModuleFlag(mods *restore.ModuleSelection, name string, val bool) error {
	switch strings.ToLower(name) {
	case "packages", "pkg":
		mods.Packages = val
	case "flatpak":
		mods.Flatpak = val
	case "files", "home":
		mods.Files = val
	case "desktop":
		mods.Desktop = val
	case "systemd", "systemd_user":
		mods.SystemdUser = val
	default:
		return fmt.Errorf("unknown module %q (valid: packages, flatpak, files, desktop, systemd)", name)
	}
	return nil
}
