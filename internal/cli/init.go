package cli

import (
	"fmt"
	"os"
	"strconv"

	"github.com/spf13/cobra"

	"github.com/lnxgrm/lur/internal/config"
	"github.com/lnxgrm/lur/internal/engine"
	"github.com/lnxgrm/lur/internal/execx"
)

func newInitCmd(runner execx.Runner, opts *rootOptions) *cobra.Command {
	var (
		passwordCommand string
		passwordFile    string
		skipRepoInit    bool
		force           bool
	)

	cmd := &cobra.Command{
		Use:   "init",
		Short: "Create lur.yaml and initialize the Restic repository",
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfgPath, err := resolveConfigPath(opts.ConfigPath)
			if err != nil {
				return err
			}

			if _, err := os.Stat(cfgPath); err == nil && !force {
				return fmt.Errorf("config already exists at %s (pass --force to overwrite)", cfgPath)
			}

			repoURI := opts.RepoURI
			if repoURI == "" {
				repoURI = os.Getenv("RESTIC_REPOSITORY")
			}
			if repoURI == "" {
				return fmt.Errorf("repository URI required: pass --repo <uri> or set RESTIC_REPOSITORY")
			}

			cfg := config.DefaultConfig(repoURI)
			cfg.Repository.PasswordCommand = passwordCommand
			cfg.Repository.PasswordFile = passwordFile

			if opts.DryRun {
				fmt.Fprintf(cmd.OutOrStdout(), "[dry-run] Would write %s for repository %s\n", cfgPath, repoURI)
				return nil
			}

			if err := config.Save(cfgPath, cfg); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Wrote configuration to %s\n", cfgPath)

			if skipRepoInit {
				return nil
			}

			creds, err := config.ResolveInitCredentials(cfg, opts.RepoURI, true)
			if err != nil {
				return err
			}
			perf := config.ResolvePerformance(cfg, config.TargetConfig{Type: config.TargetLocal})
			var extraOpts []string
			if perf.Compression != "" {
				extraOpts = append(extraOpts, "--compression", perf.Compression)
			}
			if perf.PackSizeMiB > 0 {
				extraOpts = append(extraOpts, "--pack-size", strconv.Itoa(perf.PackSizeMiB))
			}
			eng := engine.NewResticEngineWithOptions(runner, creds.Env, extraOpts)
			if _, err := eng.CheckBinary(cmd.Context()); err != nil {
				return err
			}
			created, err := eng.Init(cmd.Context())
			if err != nil {
				return err
			}
			if created {
				fmt.Fprintf(cmd.OutOrStdout(), "Initialized new Restic repository at %s\n", creds.Repository)
			} else {
				fmt.Fprintf(cmd.OutOrStdout(), "Connected to existing Restic repository at %s\n", creds.Repository)
			}
			return nil
		},
	}

	cmd.Flags().StringVar(&passwordCommand, "password-command", "", "Command to retrieve repository password (e.g. 'secret-tool lookup service lur-backup')")
	cmd.Flags().StringVar(&passwordFile, "password-file", "", "Path to 0600-protected password file")
	cmd.Flags().BoolVar(&skipRepoInit, "skip-repo-init", false, "Only write lur.yaml without calling restic init")
	cmd.Flags().BoolVar(&force, "force", false, "Overwrite existing lur.yaml")
	return cmd
}
