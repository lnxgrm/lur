package target

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/lnxgrm/lur/internal/config"
	"github.com/lnxgrm/lur/internal/execx"
)

const smbRcloneRemoteName = "lursmb"

// ParseSMBURI parses smb://[domain;]user@host[:port]/share[/subpath] into SMBConfig.
func ParseSMBURI(raw string) (*config.SMBConfig, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return nil, fmt.Errorf("parse SMB URI %q: %w", raw, err)
	}
	if !strings.EqualFold(u.Scheme, "smb") {
		return nil, fmt.Errorf("invalid SMB URI scheme %q (expected smb://)", u.Scheme)
	}
	host := u.Hostname()
	if host == "" {
		return nil, errors.New("SMB URI missing host")
	}
	var port int
	if p := u.Port(); p != "" {
		parsed, err := strconv.Atoi(p)
		if err != nil || parsed <= 0 || parsed > 65535 {
			return nil, fmt.Errorf("invalid SMB port %q", p)
		}
		port = parsed
	}

	trimmedPath := strings.Trim(u.Path, "/")
	if trimmedPath == "" {
		return nil, errors.New("SMB URI missing share name (expected smb://user@host/share[/path])")
	}
	share, subPath, _ := strings.Cut(trimmedPath, "/")

	var user, domain string
	if u.User != nil {
		rawUser := u.User.Username()
		if dom, usr, hasDom := strings.Cut(rawUser, ";"); hasDom {
			domain = dom
			user = usr
		} else {
			user = rawUser
		}
	}

	return &config.SMBConfig{
		Host:   host,
		Port:   port,
		Share:  share,
		Path:   strings.Trim(subPath, "/"),
		User:   user,
		Domain: domain,
	}, nil
}

func resolveSMBRuntime(
	ctx context.Context,
	runner execx.Runner,
	smb *config.SMBConfig,
	interactive bool,
) (string, []string, error) {
	if smb == nil || strings.TrimSpace(smb.Host) == "" || strings.TrimSpace(smb.Share) == "" {
		return "", nil, errors.New("SMB host and share are required")
	}

	env := []string{
		"RCLONE_CONFIG_LURSMB_TYPE=smb",
		"RCLONE_CONFIG_LURSMB_HOST=" + smb.Host,
	}
	if smb.Port > 0 {
		env = append(env, "RCLONE_CONFIG_LURSMB_PORT="+strconv.Itoa(smb.Port))
	}
	if smb.Domain != "" {
		env = append(env, "RCLONE_CONFIG_LURSMB_DOMAIN="+smb.Domain)
	}
	if smb.User != "" {
		env = append(env, "RCLONE_CONFIG_LURSMB_USER="+smb.User)

		sec, err := config.ResolveSMBPassword(smb, interactive)
		if err != nil {
			return "", nil, err
		}
		plain := sec.Value
		if sec.Command != "" {
			cmdRes, cmdErr := runner.Run(ctx, execx.CmdSpec{
				Name: "sh",
				Args: []string{"-c", sec.Command},
			})
			if cmdErr != nil {
				return "", nil, fmt.Errorf("execute SMB password_command: %w", cmdErr)
			}
			plain = strings.TrimRight(cmdRes.Stdout, "\r\n")
		}
		if plain != "" {
			obsRes, obsErr := runner.Run(ctx, execx.CmdSpec{
				Name:  "rclone",
				Args:  []string{"obscure", "-"},
				Stdin: strings.NewReader(plain + "\n"),
			})
			if obsErr != nil {
				return "", nil, fmt.Errorf("obscure SMB password with rclone: %w", obsErr)
			}
			obscured := strings.TrimSpace(obsRes.Stdout)
			if obscured == "" {
				return "", nil, errors.New("rclone obscure returned empty output")
			}
			env = append(env, "RCLONE_CONFIG_LURSMB_PASS="+obscured)
		}
	}

	repoPath := strings.Trim(smb.Share, "/")
	if sub := strings.Trim(smb.Path, "/"); sub != "" {
		repoPath = repoPath + "/" + sub
	}
	uri := fmt.Sprintf("rclone:%s:%s", smbRcloneRemoteName, repoPath)
	return uri, env, nil
}
