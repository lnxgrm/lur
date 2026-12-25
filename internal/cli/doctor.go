package cli

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/lnxgrm/lur/internal/config"
	"github.com/lnxgrm/lur/internal/engine"
	"github.com/lnxgrm/lur/internal/execx"
	"github.com/lnxgrm/lur/internal/provider"
	"github.com/lnxgrm/lur/internal/target"
	"github.com/lnxgrm/lur/internal/update"
)

func newDoctorCmd(runner execx.Runner, opts *rootOptions) *cobra.Command {
	return &cobra.Command{
		Use:   "doctor",
		Short: "Check required system tools, configuration, secret permissions, and target access",
		RunE: func(cmd *cobra.Command, _ []string) error {
			out := cmd.OutOrStdout()
			ctx := cmd.Context()
			osInfo := provider.DetectOS()
			home, _ := currentHomeDir()
			fmt.Fprintf(out, "lur (Linux Userdata Recovery) %s\n", Version)
			fmt.Fprintf(out, "Host OS: %s %s (%s)\n", osInfo.ID, osInfo.VersionID, osInfo.PrettyName)
			fmt.Fprintf(out, "Desktop: %s\n", emptyFallback(provider.DetectDesktopEnv(), "none/headless"))
			fmt.Fprintf(out, "Home:    %s\n\n", home)

			hasCriticalError := false

			cfgPath, err := resolveConfigPath(opts.ConfigPath)
			if err != nil {
				fmt.Fprintf(out, "  [FAIL] config path: %v\n", err)
				return err
			}
			cfg, exists, cfgErr := loadConfigOptional(cfgPath)

			needsRclone := false
			if cfgErr == nil && exists {
				for _, nt := range cfg.EffectiveTargets() {
					if nt.Target.IsEnabled() && (nt.Target.Type == config.TargetSMB || nt.Target.Type == config.TargetGDrive || nt.Target.Type == config.TargetRclone) {
						needsRclone = true
						break
					}
				}
			}

			// Check tools
			fmt.Fprintln(out, "System Tools:")
			baseEng := engine.NewResticEngine(runner, nil)
			if ver, err := baseEng.CheckBinary(ctx); err != nil {
				fmt.Fprintf(out, "  [FAIL] restic: missing (install on Fedora via: sudo dnf5 install -y restic)\n")
				hasCriticalError = true
			} else {
				fmt.Fprintf(out, "  [OK]   restic: %s\n", ver)
			}

			if ver, err := baseEng.CheckRcloneBinary(ctx); err != nil {
				if needsRclone {
					fmt.Fprintf(out, "  [FAIL] rclone: missing (required by smb/gdrive/rclone target; install on Fedora via: sudo dnf5 install -y rclone)\n")
					hasCriticalError = true
				} else {
					fmt.Fprintf(out, "  [INFO] rclone: not found (needed only for SMB/Google Drive targets)\n")
				}
			} else {
				fmt.Fprintf(out, "  [OK]   rclone: %s\n", ver)
			}

			for _, tool := range []struct {
				name     string
				required bool
			}{
				{"dnf5", true},
				{"flatpak", false},
				{"dconf", false},
				{"gnome-extensions", false},
				{"systemctl", false},
				{"restorecon", false},
				{"sudo", false},
			} {
				if p, err := runner.LookPath(tool.name); err == nil {
					fmt.Fprintf(out, "  [OK]   %s: %s\n", tool.name, p)
				} else if tool.required {
					fmt.Fprintf(out, "  [WARN] %s: not found\n", tool.name)
				} else {
					fmt.Fprintf(out, "  [INFO] %s: not found (optional)\n", tool.name)
				}
			}

			// Check config & secret file permissions
			fmt.Fprintln(out, "\nConfiguration:")
			if cfgErr != nil {
				fmt.Fprintf(out, "  [FAIL] %s: %v\n", cfgPath, cfgErr)
				return cfgErr
			}

			if rcloneConf, rErr := config.DefaultRcloneConfigPath(); rErr == nil {
				if _, statErr := os.Stat(rcloneConf); statErr == nil {
					if permErr := config.CheckStrictFilePerm(rcloneConf); permErr != nil {
						fmt.Fprintf(out, "  [FAIL] rclone.conf: %v\n", permErr)
						hasCriticalError = true
					} else {
						fmt.Fprintf(out, "  [OK]   rclone.conf: %s (0600/0400)\n", rcloneConf)
					}
				}
			}

			if !exists {
				fmt.Fprintf(out, "  [INFO] %s: not created yet (run 'lur init --repo <uri>' or 'lur target add ...')\n", cfgPath)
			} else {
				eff := cfg.EffectiveTargets()
				fmt.Fprintf(out, "  [OK]   %s: valid (%d target(s))\n", cfgPath, len(eff))
				for _, nt := range eff {
					fmt.Fprintf(out, "\nTarget %q (type=%s, profile=%s, enabled=%v, dest=%s):\n",
						nt.Name, nt.Target.Type, nt.Target.EffectiveProfile(), nt.Target.IsEnabled(), target.DestinationLabel(nt))

					if pf := nt.Target.PasswordFile; pf != "" {
						if err := config.CheckStrictFilePerm(pf); err != nil {
							fmt.Fprintf(out, "  [FAIL] password_file: %v\n", err)
							hasCriticalError = true
							continue
						}
						fmt.Fprintf(out, "  [OK]   password_file: %s (0600/0400)\n", pf)
					}
					if ef := nt.Target.EnvFile; ef != "" {
						if err := config.CheckStrictFilePerm(ef); err != nil {
							fmt.Fprintf(out, "  [FAIL] env_file: %v\n", err)
							hasCriticalError = true
							continue
						}
						fmt.Fprintf(out, "  [OK]   env_file: %s (0600/0400)\n", ef)
					}
					if nt.Target.SMB != nil && nt.Target.SMB.PasswordFile != "" {
						if err := config.CheckStrictFilePerm(nt.Target.SMB.PasswordFile); err != nil {
							fmt.Fprintf(out, "  [FAIL] smb.password_file: %v\n", err)
							hasCriticalError = true
							continue
						}
						fmt.Fprintf(out, "  [OK]   smb.password_file: %s (0600/0400)\n", nt.Target.SMB.PasswordFile)
					}

					if !nt.Target.IsEnabled() {
						fmt.Fprintln(out, "  [INFO] disabled; skipping reachability check")
						continue
					}

					if hasCriticalError {
						continue
					}
					rt, err := target.ResolveRuntime(ctx, runner, cfg, nt, false)
					if err != nil {
						fmt.Fprintf(out, "  [INFO] reachability check skipped: %v\n", err)
						continue
					}
					eng := engine.NewResticEngineWithOptions(runner, rt.Env, rt.ExtraResticOptions)
					if snaps, err := eng.Snapshots(ctx); err != nil {
						fmt.Fprintf(out, "  [WARN] repository unreachable/locked: %v\n", err)
					} else {
						fmt.Fprintf(out, "  [OK]   repository reachable (%d lur snapshot(s))\n", len(snaps))
						cInfo, cErr := eng.CryptoInfo(ctx)
						if cErr != nil {
							fmt.Fprintf(out, "  [WARN] encryption: could not verify (%v)\n", cErr)
						} else if cInfo.EncryptionValid {
							fmt.Fprintf(out, "  [OK]   encryption: verified (restic repo v%d, %s, %s KDF, %d key(s))\n",
								cInfo.Version, cInfo.Cipher, cInfo.KDF, cInfo.KeyCount)
						} else {
							fmt.Fprintf(out, "  [WARN] encryption: legacy restic repo v%d (%s, %s KDF, %d key(s); consider migrating to v2)\n",
								cInfo.Version, cInfo.Cipher, cInfo.KDF, cInfo.KeyCount)
						}
					}
				}
			}

			if selinux, err := os.ReadFile("/sys/fs/selinux/enforce"); err == nil {
				fmt.Fprintf(out, "\nSELinux enforce: %s\n", strings.TrimSpace(string(selinux)))
			}

			if releaseURL := config.ResolveReleaseURL(cfg, ""); releaseURL != "" {
				uCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
				uRes, uErr := update.Check(uCtx, update.DefaultHTTPClient(3*time.Second), releaseURL, Version, update.CurrentPlatform())
				cancel()
				if uErr != nil {
					fmt.Fprintf(out, "\nUpdate check (%s): skipped (%v)\n", releaseURL, uErr)
				} else if uRes.UpdateAvailable {
					fmt.Fprintf(out, "\n[INFO] update available: %s -> %s (run 'lur update')\n", uRes.CurrentVersion, uRes.LatestVersion)
				} else {
					fmt.Fprintf(out, "\n[OK]   lur is up to date (%s)\n", uRes.CurrentVersion)
				}
			}

			if hasCriticalError {
				return fmt.Errorf("doctor found critical issues")
			}
			return nil
		},
	}
}

func emptyFallback(val, fallback string) string {
	if strings.TrimSpace(val) == "" {
		return fallback
	}
	return val
}
