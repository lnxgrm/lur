package cli

import (
	"fmt"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/lnxgrm/lur/internal/config"
	"github.com/lnxgrm/lur/internal/execx"
	"github.com/lnxgrm/lur/internal/update"
)

func newUpdateCmd(runner execx.Runner, opts *rootOptions) *cobra.Command {
	var (
		checkOnly bool
		force     bool
		urlFlag   string
	)

	cmd := &cobra.Command{
		Use:   "update",
		Short: "Check for a newer lur release and update the binary atomically (SHA-256 verified)",
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			out := cmd.OutOrStdout()

			cfgPath, err := resolveConfigPath(opts.ConfigPath)
			if err != nil {
				return err
			}
			cfg, _, err := loadConfigOptional(cfgPath)
			if err != nil {
				return err
			}

			releaseURL := config.ResolveReleaseURL(cfg, urlFlag)
			client := update.DefaultHTTPClient(2 * time.Minute)
			res, err := update.Check(ctx, client, releaseURL, Version, update.CurrentPlatform())
			if err != nil {
				return err
			}

			if !res.UpdateAvailable && !force {
				fmt.Fprintf(out, "lur is already up to date (version %s)\n", res.CurrentVersion)
				return nil
			}

			if res.UpdateAvailable {
				fmt.Fprintf(out, "Update available: %s -> %s (%s)\n", res.CurrentVersion, res.LatestVersion, res.Platform)
			} else {
				fmt.Fprintf(out, "Forcing reinstall of version %s (%s)\n", res.LatestVersion, res.Platform)
			}
			fmt.Fprintf(out, "  Source: %s\n  SHA256: %s\n", res.DownloadURL, res.Asset.SHA256)

			if checkOnly || opts.DryRun {
				if opts.DryRun {
					fmt.Fprintln(out, "[dry-run] No binary changes applied.")
				}
				return nil
			}

			binPath, err := os.Executable()
			if err != nil {
				return fmt.Errorf("resolve current executable path: %w", err)
			}

			if err := update.Apply(ctx, client, runner, res, binPath); err != nil {
				return err
			}
			fmt.Fprintf(out, "Updated %s to version %s\n", binPath, res.LatestVersion)
			return nil
		},
	}

	cmd.Flags().BoolVar(&checkOnly, "check", false, "Only check whether a newer version is available")
	cmd.Flags().BoolVar(&force, "force", false, "Download and reinstall even if already on the latest version")
	cmd.Flags().StringVar(&urlFlag, "url", "", "Release base URL (containing latest.json) override")
	return cmd
}
