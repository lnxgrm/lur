package cli

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/lnxgrm/lur/internal/execx"
	"github.com/lnxgrm/lur/internal/schedule"
)

func newScheduleCmd(runner execx.Runner, opts *rootOptions) *cobra.Command {
	var (
		targetName string
		autoUpdate bool
	)

	cmd := &cobra.Command{
		Use:   "schedule",
		Short: "Manage automatic systemd --user backup and self-update timers",
	}
	cmd.PersistentFlags().StringVar(&targetName, "target", "", "Manage a schedule dedicated to a specific target (default: all enabled targets)")
	cmd.PersistentFlags().BoolVar(&autoUpdate, "auto-update", false, "Manage the automatic self-update timer (lur-update.timer)")

	cmd.AddCommand(
		&cobra.Command{
			Use:   "enable",
			Short: "Generate and enable systemd --user timer(s)",
			RunE: func(cmd *cobra.Command, _ []string) error {
				cfgPath, err := resolveConfigPath(opts.ConfigPath)
				if err != nil {
					return err
				}
				cfg, exists, err := loadConfigOptional(cfgPath)
				if err != nil {
					return err
				}
				if !exists && !autoUpdate {
					return fmt.Errorf("config not found at %s (run 'lur init --repo <uri>' or 'lur target add ...' first)", cfgPath)
				}
				home, err := currentHomeDir()
				if err != nil {
					return err
				}
				binPath, err := os.Executable()
				if err != nil {
					binPath = "lur"
				}

				if autoUpdate {
					if err := schedule.EnableAutoUpdate(cmd.Context(), runner, home, binPath, cfgPath, cfg); err != nil {
						return err
					}
					fmt.Fprintf(cmd.OutOrStdout(), "Enabled systemd --user auto-update timer %s (%s, randomized delay %s)\n",
						schedule.UpdateTimerName, cfg.Update.OnCalendar, cfg.Update.RandomizedDelay)
					return nil
				}

				if targetName != "" {
					if _, err := cfg.ResolveSingleTarget(targetName); err != nil {
						return err
					}
				}
				if err := schedule.Enable(cmd.Context(), runner, home, binPath, cfgPath, targetName, cfg); err != nil {
					return err
				}
				_, tmrName, _ := schedule.UnitNames(targetName)
				fmt.Fprintf(cmd.OutOrStdout(), "Enabled systemd --user timer %s (%s, randomized delay %s)\n",
					tmrName, cfg.Schedule.OnCalendar, cfg.Schedule.RandomizedDelay)

				if targetName == "" && cfg.Update.Auto {
					if err := schedule.EnableAutoUpdate(cmd.Context(), runner, home, binPath, cfgPath, cfg); err != nil {
						return err
					}
					fmt.Fprintf(cmd.OutOrStdout(), "Enabled systemd --user auto-update timer %s (%s)\n",
						schedule.UpdateTimerName, cfg.Update.OnCalendar)
				}
				return nil
			},
		},
		&cobra.Command{
			Use:   "disable",
			Short: "Disable and remove systemd --user timer(s)",
			RunE: func(cmd *cobra.Command, _ []string) error {
				home, err := currentHomeDir()
				if err != nil {
					return err
				}
				if autoUpdate {
					if err := schedule.DisableAutoUpdate(cmd.Context(), runner, home); err != nil {
						return err
					}
					fmt.Fprintf(cmd.OutOrStdout(), "Disabled and removed systemd --user auto-update units for %s.\n", schedule.UpdateTimerName)
					return nil
				}
				if err := schedule.Disable(cmd.Context(), runner, home, targetName); err != nil {
					return err
				}
				_, tmrName, _ := schedule.UnitNames(targetName)
				fmt.Fprintf(cmd.OutOrStdout(), "Disabled and removed systemd --user units for %s.\n", tmrName)
				return nil
			},
		},
		&cobra.Command{
			Use:   "status",
			Short: "Show systemd --user timer status",
			RunE: func(cmd *cobra.Command, _ []string) error {
				home, err := currentHomeDir()
				if err != nil {
					return err
				}
				if autoUpdate {
					out, err := schedule.AutoUpdateStatus(cmd.Context(), runner, home)
					if err != nil {
						return err
					}
					fmt.Fprint(cmd.OutOrStdout(), out)
					return nil
				}
				out, err := schedule.Status(cmd.Context(), runner, home, targetName)
				if err != nil {
					return err
				}
				fmt.Fprint(cmd.OutOrStdout(), out)
				return nil
			},
		},
	)

	return cmd
}
