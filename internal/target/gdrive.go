package target

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/lnxgrm/lur/internal/config"
	"github.com/lnxgrm/lur/internal/execx"
)

const DefaultGDriveTPSLimit = 8

var unsafeRemoteChars = regexp.MustCompile(`[^a-zA-Z0-9_-]+`)

// DefaultGDriveRemoteName returns a deterministic rclone remote name for a target.
func DefaultGDriveRemoteName(targetName string) string {
	clean := unsafeRemoteChars.ReplaceAllString(targetName, "_")
	clean = strings.Trim(clean, "_")
	if clean == "" {
		clean = "gdrive"
	}
	if strings.HasPrefix(clean, "lur_") {
		return clean
	}
	return "lur_" + clean
}

func resolveGDriveRuntime(targetName string, gd *config.GDriveConfig) (string, []string, []string, string, error) {
	if gd == nil {
		return "", nil, nil, "", fmt.Errorf("gdrive configuration is nil")
	}

	remote := strings.TrimSpace(gd.RemoteName)
	if remote == "" {
		remote = DefaultGDriveRemoteName(targetName)
	}

	var env []string
	var confPath string
	if !gd.UseSystemRcloneConfig {
		confPath = strings.TrimSpace(gd.RcloneConfigPath)
		if confPath == "" {
			var err error
			confPath, err = config.DefaultRcloneConfigPath()
			if err != nil {
				return "", nil, nil, "", err
			}
		}
		if err := config.CheckStrictFilePerm(confPath); err != nil {
			return "", nil, nil, "", fmt.Errorf("rclone config %s invalid (run 'lur target add gdrive' or 'chmod 0600 %s'): %w", confPath, confPath, err)
		}
		env = append(env, "RCLONE_CONFIG="+confPath)
	}

	tps := gd.TPSLimit
	if tps <= 0 {
		tps = DefaultGDriveTPSLimit
	}
	opts := []string{"-o", fmt.Sprintf("rclone.args=serve restic --stdio --tpslimit=%d --drive-chunk-size=64M --fast-list", tps)}
	uri := fmt.Sprintf("rclone:%s:%s", remote, strings.Trim(gd.Path, "/"))
	return uri, env, opts, confPath, nil
}

// HasRcloneRemote checks whether remoteName is configured in rcloneConfPath (or default rclone config).
func HasRcloneRemote(ctx context.Context, runner execx.Runner, rcloneConfPath, remoteName string) bool {
	args := []string{"listremotes"}
	if rcloneConfPath != "" {
		if _, err := os.Stat(rcloneConfPath); err != nil {
			return false
		}
		args = append([]string{"--config", rcloneConfPath}, args...)
	}
	res, err := runner.Run(ctx, execx.CmdSpec{
		Name: "rclone",
		Args: args,
	})
	if err != nil {
		return false
	}
	want := remoteName + ":"
	for _, line := range strings.Split(res.Stdout, "\n") {
		if strings.TrimSpace(line) == want {
			return true
		}
	}
	return false
}

// SetupGDriveOAuth runs the interactive rclone OAuth2 setup for Google Drive into rcloneConfPath (0600).
func SetupGDriveOAuth(ctx context.Context, rcloneConfPath, remoteName, clientID, clientSecret string) error {
	if rcloneConfPath == "" {
		var err error
		rcloneConfPath, err = config.DefaultRcloneConfigPath()
		if err != nil {
			return err
		}
	}
	if err := os.MkdirAll(filepath.Dir(rcloneConfPath), 0o700); err != nil {
		return fmt.Errorf("create rclone config dir: %w", err)
	}

	args := []string{"--config", rcloneConfPath, "config", "create", remoteName, "drive"}
	if strings.TrimSpace(clientID) != "" {
		args = append(args, "client_id", strings.TrimSpace(clientID))
	}
	if strings.TrimSpace(clientSecret) != "" {
		args = append(args, "client_secret", strings.TrimSpace(clientSecret))
	}
	args = append(args, "scope", "drive")

	cmd := exec.CommandContext(ctx, "rclone", args...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("rclone Google Drive OAuth setup failed: %w", err)
	}
	if err := os.Chmod(rcloneConfPath, 0o600); err != nil {
		return fmt.Errorf("enforce 0600 permissions on %s: %w", rcloneConfPath, err)
	}
	return nil
}
