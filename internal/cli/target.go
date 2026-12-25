package cli

import (
	"fmt"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/lnxgrm/lur/internal/config"
	"github.com/lnxgrm/lur/internal/execx"
	"github.com/lnxgrm/lur/internal/target"
)

func newTargetCmd(runner execx.Runner, opts *rootOptions) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "target",
		Short: "Manage named backup targets (local, smb, gdrive, rclone)",
	}

	addCmd := &cobra.Command{
		Use:   "add",
		Short: "Add or update a backup target in lur.yaml",
	}
	addCmd.AddCommand(
		newTargetAddSMBCmd(runner, opts),
		newTargetAddGDriveCmd(runner, opts),
		newTargetAddLocalCmd(runner, opts),
		newTargetAddRcloneCmd(runner, opts),
	)

	cmd.AddCommand(
		addCmd,
		newTargetListCmd(opts),
		newTargetTestCmd(runner, opts),
		newTargetRemoveCmd(opts),
	)
	return cmd
}

type commonTargetFlags struct {
	Profile         string
	PasswordCommand string
	PasswordFile    string
	EnvFile         string
	Include         []string
	Exclude         []string
	SetDefault      bool
	InitRepo        bool
}

func bindCommonTargetFlags(cmd *cobra.Command, f *commonTargetFlags, defaultProfile string) {
	cmd.Flags().StringVar(&f.Profile, "profile", defaultProfile, "Data profile: full, essentials, or custom")
	cmd.Flags().StringVar(&f.PasswordCommand, "password-command", "", "Command to retrieve Restic repository password")
	cmd.Flags().StringVar(&f.PasswordFile, "password-file", "", "Path to 0600-protected Restic repository password file")
	cmd.Flags().StringVar(&f.EnvFile, "env-file", "", "Path to 0600-protected env file for backend credentials")
	cmd.Flags().StringSliceVar(&f.Include, "include", nil, "Additional (or custom) paths relative to $HOME")
	cmd.Flags().StringSliceVar(&f.Exclude, "exclude", nil, "Additional exclude patterns for this target")
	cmd.Flags().BoolVar(&f.SetDefault, "default", false, "Set this target as default_target")
	cmd.Flags().BoolVar(&f.InitRepo, "init", false, "Initialize Restic repository immediately after adding target")
}

func saveTargetAndMaybeInit(
	cmd *cobra.Command,
	runner execx.Runner,
	opts *rootOptions,
	name string,
	tc config.TargetConfig,
	f commonTargetFlags,
) error {
	if err := config.ValidateTargetName(name); err != nil {
		return err
	}
	tc.Profile = f.Profile
	tc.PasswordCommand = f.PasswordCommand
	tc.PasswordFile = f.PasswordFile
	tc.EnvFile = f.EnvFile
	tc.Include = f.Include
	tc.Exclude = f.Exclude

	cfgPath, err := resolveConfigPath(opts.ConfigPath)
	if err != nil {
		return err
	}
	cfg, _, err := loadConfigOptional(cfgPath)
	if err != nil {
		return err
	}
	if cfg.Targets == nil {
		cfg.Targets = make(map[string]config.TargetConfig)
	}
	cfg.Targets[name] = tc
	if f.SetDefault || cfg.DefaultTarget == "" {
		cfg.DefaultTarget = name
	}

	if opts.DryRun {
		fmt.Fprintf(cmd.OutOrStdout(), "[dry-run] Would save target %q (type=%s, profile=%s) to %s\n",
			name, tc.Type, tc.EffectiveProfile(), cfgPath)
		return nil
	}

	if err := config.Save(cfgPath, cfg); err != nil {
		return err
	}
	fmt.Fprintf(cmd.OutOrStdout(), "Saved target %q (type=%s, profile=%s) in %s\n",
		name, tc.Type, tc.EffectiveProfile(), cfgPath)

	if f.InitRepo {
		nt := config.NamedTarget{Name: name, Target: tc}
		rt, err := target.ResolveRuntimeForInit(cmd.Context(), runner, cfg, nt, true)
		if err != nil {
			return err
		}
		eng, err := newEngineForRuntime(cmd.Context(), runner, rt)
		if err != nil {
			return err
		}
		created, err := eng.Init(cmd.Context())
		if err != nil {
			return err
		}
		if created {
			fmt.Fprintf(cmd.OutOrStdout(), "Initialized new Restic repository for %q (%s)\n", name, target.DestinationLabel(nt))
		} else {
			fmt.Fprintf(cmd.OutOrStdout(), "Connected to existing Restic repository for %q (%s)\n", name, target.DestinationLabel(nt))
		}
	}
	return nil
}

func newTargetAddSMBCmd(runner execx.Runner, opts *rootOptions) *cobra.Command {
	var (
		uri        string
		smbPassCmd string
		smbPassFil string
		common     commonTargetFlags
	)
	cmd := &cobra.Command{
		Use:   "smb <name>",
		Short: "Add a rootless SMB share target (via rclone)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			smbCfg, err := target.ParseSMBURI(uri)
			if err != nil {
				return err
			}
			smbCfg.PasswordCommand = smbPassCmd
			smbCfg.PasswordFile = smbPassFil
			tc := config.TargetConfig{
				Type: config.TargetSMB,
				SMB:  smbCfg,
			}
			return saveTargetAndMaybeInit(cmd, runner, opts, args[0], tc, common)
		},
	}
	cmd.Flags().StringVar(&uri, "uri", "", "SMB share URI: smb://[domain;]user@host[:port]/share[/subpath]")
	cmd.Flags().StringVar(&smbPassCmd, "smb-password-command", "", "Command to retrieve SMB password (e.g. 'secret-tool lookup service lur-smb')")
	cmd.Flags().StringVar(&smbPassFil, "smb-password-file", "", "Path to 0600-protected SMB password file")
	_ = cmd.MarkFlagRequired("uri")
	bindCommonTargetFlags(cmd, &common, config.ProfileFull)
	return cmd
}

func newTargetAddGDriveCmd(runner execx.Runner, opts *rootOptions) *cobra.Command {
	var (
		remotePath         string
		remoteName         string
		clientID           string
		clientSecret       string
		tpsLimit           int
		systemRcloneRemote string
		skipOAuth          bool
		common             commonTargetFlags
	)
	cmd := &cobra.Command{
		Use:   "gdrive <name>",
		Short: "Add a Google Drive target (defaults to essentials profile)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := args[0]
			if err := config.ValidateTargetName(name); err != nil {
				return err
			}
			gd := &config.GDriveConfig{
				Path:     strings.Trim(remotePath, "/"),
				TPSLimit: tpsLimit,
			}
			if systemRcloneRemote != "" {
				gd.UseSystemRcloneConfig = true
				gd.RemoteName = strings.TrimSuffix(systemRcloneRemote, ":")
			} else {
				if remoteName == "" {
					remoteName = target.DefaultGDriveRemoteName(name)
				}
				gd.RemoteName = remoteName
				confPath, err := config.DefaultRcloneConfigPath()
				if err != nil {
					return err
				}
				gd.RcloneConfigPath = confPath
				if !skipOAuth && !opts.DryRun && !target.HasRcloneRemote(cmd.Context(), runner, confPath, remoteName) {
					if _, err := runner.LookPath("rclone"); err != nil {
						return fmt.Errorf("rclone required for Google Drive setup (install via: sudo dnf5 install -y rclone): %w", err)
					}
					cid := clientID
					if cid == "" {
						cid = os.Getenv("LUR_GDRIVE_CLIENT_ID")
					}
					csec := clientSecret
					if csec == "" {
						csec = os.Getenv("LUR_GDRIVE_CLIENT_SECRET")
					}
					fmt.Fprintf(cmd.OutOrStdout(), "Starting Google Drive OAuth setup into %s (remote %q)...\n", confPath, remoteName)
					if err := target.SetupGDriveOAuth(cmd.Context(), confPath, remoteName, cid, csec); err != nil {
						return err
					}
				}
			}

			tc := config.TargetConfig{
				Type:   config.TargetGDrive,
				GDrive: gd,
			}
			return saveTargetAndMaybeInit(cmd, runner, opts, name, tc, common)
		},
	}
	cmd.Flags().StringVar(&remotePath, "path", "Backups/lur", "Destination folder path inside Google Drive")
	cmd.Flags().StringVar(&remoteName, "remote-name", "", "rclone remote name inside ~/.config/lur/rclone.conf")
	cmd.Flags().StringVar(&clientID, "client-id", "", "Optional Google Cloud OAuth Client ID (recommended to avoid shared rate limits)")
	cmd.Flags().StringVar(&clientSecret, "client-secret", "", "Optional Google Cloud OAuth Client Secret")
	cmd.Flags().IntVar(&tpsLimit, "tps-limit", target.DefaultGDriveTPSLimit, "rclone transactions-per-second limit")
	cmd.Flags().StringVar(&systemRcloneRemote, "system-rclone-remote", "", "Reuse an existing remote from ~/.config/rclone/rclone.conf")
	cmd.Flags().BoolVar(&skipOAuth, "skip-oauth", false, "Skip interactive rclone OAuth setup")
	bindCommonTargetFlags(cmd, &common, config.ProfileEssentials)
	return cmd
}

func newTargetAddLocalCmd(runner execx.Runner, opts *rootOptions) *cobra.Command {
	var (
		uri    string
		common commonTargetFlags
	)
	cmd := &cobra.Command{
		Use:   "local <name>",
		Short: "Add a local/mounted/SFTP/S3 Restic target",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			tc := config.TargetConfig{
				Type: config.TargetLocal,
				URI:  uri,
			}
			return saveTargetAndMaybeInit(cmd, runner, opts, args[0], tc, common)
		},
	}
	cmd.Flags().StringVar(&uri, "uri", "", "Repository path or Restic URI (e.g. /mnt/nas/lur, sftp:..., s3:...)")
	_ = cmd.MarkFlagRequired("uri")
	bindCommonTargetFlags(cmd, &common, config.ProfileFull)
	return cmd
}

func newTargetAddRcloneCmd(runner execx.Runner, opts *rootOptions) *cobra.Command {
	var (
		remoteName string
		remotePath string
		confPath   string
		tpsLimit   int
		common     commonTargetFlags
	)
	cmd := &cobra.Command{
		Use:   "rclone <name>",
		Short: "Add a generic rclone remote target",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			tc := config.TargetConfig{
				Type: config.TargetRclone,
				Rclone: &config.RcloneConfig{
					RemoteName: strings.TrimSuffix(remoteName, ":"),
					Path:       strings.TrimPrefix(remotePath, "/"),
					TPSLimit:   tpsLimit,
					ConfigPath: confPath,
				},
			}
			return saveTargetAndMaybeInit(cmd, runner, opts, args[0], tc, common)
		},
	}
	cmd.Flags().StringVar(&remoteName, "remote", "", "rclone remote name")
	cmd.Flags().StringVar(&remotePath, "path", "", "Subpath inside rclone remote")
	cmd.Flags().StringVar(&confPath, "rclone-config", "", "Optional path to 0600-protected rclone.conf")
	cmd.Flags().IntVar(&tpsLimit, "tps-limit", 0, "Optional rclone transactions-per-second limit")
	_ = cmd.MarkFlagRequired("remote")
	bindCommonTargetFlags(cmd, &common, config.ProfileFull)
	return cmd
}

func newTargetListCmd(opts *rootOptions) *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List configured backup targets",
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfgPath, err := resolveConfigPath(opts.ConfigPath)
			if err != nil {
				return err
			}
			cfg, _, err := loadConfigOptional(cfgPath)
			if err != nil {
				return err
			}
			eff := cfg.EffectiveTargets()
			if len(eff) == 0 {
				fmt.Fprintln(cmd.OutOrStdout(), "No backup targets configured.")
				return nil
			}
			tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
			fmt.Fprintln(tw, "NAME\tTYPE\tPROFILE\tENABLED\tDEFAULT\tDESTINATION")
			for _, nt := range eff {
				isDef := ""
				if nt.Name == cfg.DefaultTarget || (cfg.DefaultTarget == "" && len(eff) == 1) {
					isDef = "*"
				}
				fmt.Fprintf(tw, "%s\t%s\t%s\t%v\t%s\t%s\n",
					nt.Name,
					nt.Target.Type,
					nt.Target.EffectiveProfile(),
					nt.Target.IsEnabled(),
					isDef,
					target.DestinationLabel(nt),
				)
			}
			return tw.Flush()
		},
	}
}

func newTargetTestCmd(runner execx.Runner, opts *rootOptions) *cobra.Command {
	return &cobra.Command{
		Use:   "test <name>",
		Short: "Verify credentials and repository reachability for a target",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfgPath, err := resolveConfigPath(opts.ConfigPath)
			if err != nil {
				return err
			}
			cfg, _, err := loadConfigOptional(cfgPath)
			if err != nil {
				return err
			}
			nt, err := cfg.ResolveSingleTarget(args[0])
			if err != nil {
				return err
			}
			rt, err := target.ResolveRuntime(cmd.Context(), runner, cfg, nt, true)
			if err != nil {
				return err
			}
			eng, err := newEngineForRuntime(cmd.Context(), runner, rt)
			if err != nil {
				return err
			}
			snaps, err := eng.Snapshots(cmd.Context())
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "[OK] Target %q (%s, profile=%s) reachable (%d lur snapshot(s))\n",
				nt.Name, target.DestinationLabel(nt), rt.Profile, len(snaps))
			return nil
		},
	}
}

func newTargetRemoveCmd(opts *rootOptions) *cobra.Command {
	return &cobra.Command{
		Use:   "remove <name>",
		Short: "Remove a named target from lur.yaml",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := args[0]
			cfgPath, err := resolveConfigPath(opts.ConfigPath)
			if err != nil {
				return err
			}
			cfg, exists, err := loadConfigOptional(cfgPath)
			if err != nil {
				return err
			}
			if !exists {
				return fmt.Errorf("config not found at %s", cfgPath)
			}
			if _, ok := cfg.Targets[name]; !ok {
				return fmt.Errorf("target %q not found in %s", name, cfgPath)
			}
			delete(cfg.Targets, name)
			if cfg.DefaultTarget == name {
				cfg.DefaultTarget = ""
				eff := cfg.EffectiveTargets()
				if len(eff) > 0 && len(cfg.Targets) > 0 {
					cfg.DefaultTarget = eff[0].Name
				}
			}
			if err := config.Save(cfgPath, cfg); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Removed target %q from %s\n", name, cfgPath)
			return nil
		},
	}
}
