package target

import (
	"context"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/lnxgrm/lur/internal/config"
	"github.com/lnxgrm/lur/internal/execx"
)

// Runtime contains the resolved Restic repository URI, env vars, and global options for a target.
type Runtime struct {
	TargetName         string
	TargetType         string
	Profile            string
	RepositoryURI      string
	Env                []string
	ExtraResticOptions []string
	ReadConcurrency    int
	NeedsRclone        bool
	RcloneConfigPath   string
}

// DestinationLabel returns a human-readable, secret-free destination summary.
func DestinationLabel(nt config.NamedTarget) string {
	t := nt.Target
	switch t.Type {
	case "", config.TargetLocal:
		return t.URI
	case config.TargetSMB:
		if t.SMB == nil {
			return "smb://"
		}
		userPart := ""
		if t.SMB.User != "" {
			if t.SMB.Domain != "" {
				userPart = t.SMB.Domain + ";" + t.SMB.User + "@"
			} else {
				userPart = t.SMB.User + "@"
			}
		}
		portPart := ""
		if t.SMB.Port > 0 && t.SMB.Port != 445 {
			portPart = fmt.Sprintf(":%d", t.SMB.Port)
		}
		pathPart := strings.Trim(t.SMB.Path, "/")
		if pathPart != "" {
			return fmt.Sprintf("smb://%s%s%s/%s/%s", userPart, t.SMB.Host, portPart, t.SMB.Share, pathPart)
		}
		return fmt.Sprintf("smb://%s%s%s/%s", userPart, t.SMB.Host, portPart, t.SMB.Share)
	case config.TargetGDrive:
		if t.GDrive == nil {
			return "gdrive://"
		}
		remote := t.GDrive.RemoteName
		if remote == "" {
			remote = DefaultGDriveRemoteName(nt.Name)
		}
		return fmt.Sprintf("rclone:%s:%s", remote, strings.Trim(t.GDrive.Path, "/"))
	case config.TargetRclone:
		if t.Rclone == nil {
			return "rclone:"
		}
		return fmt.Sprintf("rclone:%s:%s", t.Rclone.RemoteName, strings.Trim(t.Rclone.Path, "/"))
	default:
		return t.URI
	}
}

// ResolveRuntime resolves Restic credentials and backend-specific rclone configuration for nt.
func ResolveRuntime(
	ctx context.Context,
	runner execx.Runner,
	cfg *config.Config,
	nt config.NamedTarget,
	interactive bool,
) (Runtime, error) {
	return resolveRuntime(ctx, runner, cfg, nt, interactive, false)
}

// ResolveRuntimeForInit resolves runtime for initialization, enforcing strong interactive password rules.
func ResolveRuntimeForInit(
	ctx context.Context,
	runner execx.Runner,
	cfg *config.Config,
	nt config.NamedTarget,
	interactive bool,
) (Runtime, error) {
	return resolveRuntime(ctx, runner, cfg, nt, interactive, true)
}

func resolveRuntime(
	ctx context.Context,
	runner execx.Runner,
	cfg *config.Config,
	nt config.NamedTarget,
	interactive bool,
	forInit bool,
) (Runtime, error) {
	t := nt.Target
	if t.Type == "" {
		t.Type = config.TargetLocal
	}
	perf := config.ResolvePerformance(cfg, t)
	rt := Runtime{
		TargetName:      nt.Name,
		TargetType:      t.Type,
		Profile:         t.EffectiveProfile(),
		ReadConcurrency: perf.ReadConcurrency,
	}

	var repoURI string
	var extraEnv []string

	switch t.Type {
	case config.TargetLocal:
		repoURI = t.URI
		if perf.Connections > 0 {
			rt.ExtraResticOptions = append(rt.ExtraResticOptions, "-o", "local.connections="+strconv.Itoa(perf.Connections))
		}
	case config.TargetSMB:
		if _, err := runner.LookPath("rclone"); err != nil {
			return rt, fmt.Errorf("rclone binary required for SMB target %q (install on Fedora via: sudo dnf5 install -y rclone): %w", nt.Name, err)
		}
		rt.NeedsRclone = true
		uri, smbEnv, err := resolveSMBRuntime(ctx, runner, t.SMB, interactive)
		if err != nil {
			return rt, fmt.Errorf("resolve SMB target %q: %w", nt.Name, err)
		}
		repoURI = uri
		extraEnv = append(extraEnv, smbEnv...)
		if perf.Connections > 0 {
			rt.ExtraResticOptions = append(rt.ExtraResticOptions, "-o", "rclone.connections="+strconv.Itoa(perf.Connections))
		}
	case config.TargetGDrive:
		if _, err := runner.LookPath("rclone"); err != nil {
			return rt, fmt.Errorf("rclone binary required for Google Drive target %q (install on Fedora via: sudo dnf5 install -y rclone): %w", nt.Name, err)
		}
		rt.NeedsRclone = true
		uri, gdEnv, gdOpts, confPath, err := resolveGDriveRuntime(nt.Name, t.GDrive)
		if err != nil {
			return rt, fmt.Errorf("resolve Google Drive target %q: %w", nt.Name, err)
		}
		repoURI = uri
		rt.RcloneConfigPath = confPath
		extraEnv = append(extraEnv, gdEnv...)
		rt.ExtraResticOptions = append(rt.ExtraResticOptions, gdOpts...)
		if perf.Connections > 0 {
			rt.ExtraResticOptions = append(rt.ExtraResticOptions, "-o", "rclone.connections="+strconv.Itoa(perf.Connections))
		}
	case config.TargetRclone:
		if _, err := runner.LookPath("rclone"); err != nil {
			return rt, fmt.Errorf("rclone binary required for rclone target %q (install on Fedora via: sudo dnf5 install -y rclone): %w", nt.Name, err)
		}
		rt.NeedsRclone = true
		uri, rcEnv, rcOpts, confPath, err := resolveGenericRcloneRuntime(t.Rclone)
		if err != nil {
			return rt, fmt.Errorf("resolve rclone target %q: %w", nt.Name, err)
		}
		repoURI = uri
		rt.RcloneConfigPath = confPath
		extraEnv = append(extraEnv, rcEnv...)
		rt.ExtraResticOptions = append(rt.ExtraResticOptions, rcOpts...)
		if perf.Connections > 0 {
			rt.ExtraResticOptions = append(rt.ExtraResticOptions, "-o", "rclone.connections="+strconv.Itoa(perf.Connections))
		}
	default:
		return rt, fmt.Errorf("unsupported target type %q", t.Type)
	}

	if perf.Compression != "" {
		rt.ExtraResticOptions = append(rt.ExtraResticOptions, "--compression", perf.Compression)
	}
	if perf.PackSizeMiB > 0 {
		rt.ExtraResticOptions = append(rt.ExtraResticOptions, "--pack-size", strconv.Itoa(perf.PackSizeMiB))
	}

	var creds config.ResolvedCredentials
	var err error
	if forInit {
		creds, err = config.ResolveTargetInitCredentials(cfg, t, repoURI, interactive)
	} else {
		creds, err = config.ResolveTargetCredentials(cfg, t, repoURI, interactive)
	}
	if err != nil {
		return rt, err
	}

	rt.RepositoryURI = creds.Repository
	rt.Env = append(rt.Env, creds.Env...)
	rt.Env = append(rt.Env, extraEnv...)
	return rt, nil
}

func resolveGenericRcloneRuntime(rc *config.RcloneConfig) (string, []string, []string, string, error) {
	if rc == nil || strings.TrimSpace(rc.RemoteName) == "" {
		return "", nil, nil, "", fmt.Errorf("rclone remote_name is required")
	}
	var env []string
	var confPath string
	if strings.TrimSpace(rc.ConfigPath) != "" {
		confPath = filepath.Clean(rc.ConfigPath)
		if err := config.CheckStrictFilePerm(confPath); err != nil {
			return "", nil, nil, "", err
		}
		env = append(env, "RCLONE_CONFIG="+confPath)
	}
	var opts []string
	if rc.TPSLimit > 0 {
		opts = append(opts, "-o", fmt.Sprintf("rclone.args=serve restic --stdio --tpslimit=%d", rc.TPSLimit))
	}
	uri := fmt.Sprintf("rclone:%s:%s", rc.RemoteName, strings.TrimPrefix(rc.Path, "/"))
	return uri, env, opts, confPath, nil
}
