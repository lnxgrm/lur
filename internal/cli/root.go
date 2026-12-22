package cli

import (
	"context"
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/lnxgrm/lur/internal/config"
	"github.com/lnxgrm/lur/internal/engine"
	"github.com/lnxgrm/lur/internal/execx"
	"github.com/lnxgrm/lur/internal/target"
)

// Version is overridden at build time via -ldflags.
var Version = "dev"

type rootOptions struct {
	ConfigPath string
	RepoURI    string
	Verbose    bool
	DryRun     bool
	NoProgress bool
}

// Execute runs the root lur CLI command.
func Execute() error {
	return NewRootCmd(execx.NewOSRunner()).Execute()
}

// NewRootCmd constructs the cobra command tree for lur.
func NewRootCmd(runner execx.Runner) *cobra.Command {
	opts := &rootOptions{}

	cmd := &cobra.Command{
		Use:          "lur",
		Short:        "lur (Linux Userdata Recovery) - backup and restore Linux apps, settings, and userdata",
		Version:      Version,
		SilenceUsage: true,
	}

	cmd.PersistentFlags().StringVar(&opts.ConfigPath, "config", "", "Path to lur.yaml (default: $XDG_CONFIG_HOME/lur/lur.yaml)")
	cmd.PersistentFlags().StringVar(&opts.RepoURI, "repo", "", "Restic repository URI override")
	cmd.PersistentFlags().BoolVarP(&opts.Verbose, "verbose", "v", false, "Verbose output")
	cmd.PersistentFlags().BoolVar(&opts.DryRun, "dry-run", false, "Simulate actions without writing changes")
	cmd.PersistentFlags().BoolVar(&opts.NoProgress, "no-progress", false, "Disable live progress bars and spinners")

	cmd.AddCommand(
		newInitCmd(runner, opts),
		newTargetCmd(runner, opts),
		newBackupCmd(runner, opts),
		newRestoreCmd(runner, opts),
		newListCmd(runner, opts),
		newInspectCmd(runner, opts),
		newDoctorCmd(runner, opts),
		newScheduleCmd(runner, opts),
		newUpdateCmd(runner, opts),
	)

	return cmd
}

func resolveConfigPath(flagVal string) (string, error) {
	if flagVal != "" {
		return flagVal, nil
	}
	return config.DefaultConfigPath()
}

func loadConfigOptional(path string) (*config.Config, bool, error) {
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return config.DefaultConfig(""), false, nil
	}
	cfg, err := config.Load(path)
	if err != nil {
		return nil, true, err
	}
	return cfg, true, nil
}

func currentHomeDir() (string, error) {
	if h := os.Getenv("HOME"); h != "" {
		return h, nil
	}
	h, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory: %w", err)
	}
	return h, nil
}

type targetSelectFlags struct {
	TargetName         string
	SMBURI             string
	GDrivePath         string
	GDriveClientID     string
	GDriveClientSecret string
}

func resolveRuntimeForCommand(
	ctx context.Context,
	runner execx.Runner,
	opts *rootOptions,
	sel targetSelectFlags,
	setupGDriveIfMissing bool,
) (target.Runtime, *config.Config, error) {
	cfgPath, err := resolveConfigPath(opts.ConfigPath)
	if err != nil {
		return target.Runtime{}, nil, err
	}
	cfg, _, err := loadConfigOptional(cfgPath)
	if err != nil {
		return target.Runtime{}, nil, err
	}

	if sel.SMBURI != "" {
		smbCfg, err := target.ParseSMBURI(sel.SMBURI)
		if err != nil {
			return target.Runtime{}, cfg, err
		}
		nt := config.NamedTarget{
			Name: "smb-cli",
			Target: config.TargetConfig{
				Type: config.TargetSMB,
				SMB:  smbCfg,
			},
		}
		rt, err := target.ResolveRuntime(ctx, runner, cfg, nt, true)
		return rt, cfg, err
	}

	if sel.GDrivePath != "" {
		confPath, err := config.DefaultRcloneConfigPath()
		if err != nil {
			return target.Runtime{}, cfg, err
		}
		remoteName := target.DefaultGDriveRemoteName("gdrive")
		if setupGDriveIfMissing && !target.HasRcloneRemote(ctx, runner, confPath, remoteName) {
			cid := sel.GDriveClientID
			if cid == "" {
				cid = os.Getenv("LUR_GDRIVE_CLIENT_ID")
			}
			csec := sel.GDriveClientSecret
			if csec == "" {
				csec = os.Getenv("LUR_GDRIVE_CLIENT_SECRET")
			}
			if err := target.SetupGDriveOAuth(ctx, confPath, remoteName, cid, csec); err != nil {
				return target.Runtime{}, cfg, err
			}
		}
		nt := config.NamedTarget{
			Name: "gdrive-cli",
			Target: config.TargetConfig{
				Type: config.TargetGDrive,
				GDrive: &config.GDriveConfig{
					RemoteName:       remoteName,
					Path:             sel.GDrivePath,
					RcloneConfigPath: confPath,
				},
			},
		}
		rt, err := target.ResolveRuntime(ctx, runner, cfg, nt, true)
		return rt, cfg, err
	}

	if opts.RepoURI != "" || os.Getenv("RESTIC_REPOSITORY") != "" {
		repo := opts.RepoURI
		if repo == "" {
			repo = os.Getenv("RESTIC_REPOSITORY")
		}
		nt := config.NamedTarget{
			Name: "cli",
			Target: config.TargetConfig{
				Type: config.TargetLocal,
				URI:  repo,
			},
		}
		rt, err := target.ResolveRuntime(ctx, runner, cfg, nt, true)
		return rt, cfg, err
	}

	nt, err := cfg.ResolveSingleTarget(sel.TargetName)
	if err != nil {
		return target.Runtime{}, cfg, err
	}
	rt, err := target.ResolveRuntime(ctx, runner, cfg, nt, true)
	return rt, cfg, err
}

func newEngineForRuntime(ctx context.Context, runner execx.Runner, rt target.Runtime) (*engine.ResticEngine, error) {
	eng := engine.NewResticEngineWithOptions(runner, rt.Env, rt.ExtraResticOptions)
	if _, err := eng.CheckBinary(ctx); err != nil {
		return nil, err
	}
	if rt.NeedsRclone {
		if _, err := eng.CheckRcloneBinary(ctx); err != nil {
			return nil, err
		}
	}
	return eng, nil
}
