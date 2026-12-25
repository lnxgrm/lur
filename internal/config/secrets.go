package config

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/term"
)

// MinNewPasswordLength enforces minimum passphrase length for newly created repositories
// when entered interactively.
const MinNewPasswordLength = 12

// ResolvedCredentials holds repository URI and subprocess env vars for Restic.
type ResolvedCredentials struct {
	Repository string
	Env        []string
	Source     string
}

// DefaultRcloneConfigPath resolves $XDG_CONFIG_HOME/lur/rclone.conf or ~/.config/lur/rclone.conf.
func DefaultRcloneConfigPath() (string, error) {
	if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
		return filepath.Join(xdg, "lur", "rclone.conf"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory: %w", err)
	}
	return filepath.Join(home, ".config", "lur", "rclone.conf"), nil
}

// ResolveCredentials resolves repository URI, optional env_file, and password
// following precedence: Env -> password_command -> 0600 password_file -> TTY prompt.
func ResolveCredentials(cfg *Config, repoOverride string, interactive bool) (ResolvedCredentials, error) {
	return resolveCredentialsWithPrompter(cfg, repoOverride, interactive, os.Stderr, defaultPromptPassword)
}

// ResolveInitCredentials resolves credentials for repository initialization, enforcing
// MinNewPasswordLength and confirmation when entered interactively.
func ResolveInitCredentials(cfg *Config, repoOverride string, interactive bool) (ResolvedCredentials, error) {
	return resolveCredentialsWithOptions(cfg, repoOverride, interactive, true, os.Stderr, defaultPromptCustomPassword)
}

// ResolveTargetCredentials resolves Restic credentials for a specific TargetConfig,
// falling back to global cfg.Repository settings when target-level credential fields are empty.
func ResolveTargetCredentials(cfg *Config, target TargetConfig, repoOverride string, interactive bool) (ResolvedCredentials, error) {
	return resolveTargetCredentials(cfg, target, repoOverride, interactive, false)
}

// ResolveTargetInitCredentials resolves credentials for target initialization, enforcing
// MinNewPasswordLength and confirmation when entered interactively.
func ResolveTargetInitCredentials(cfg *Config, target TargetConfig, repoOverride string, interactive bool) (ResolvedCredentials, error) {
	return resolveTargetCredentials(cfg, target, repoOverride, interactive, true)
}

func resolveTargetCredentials(cfg *Config, target TargetConfig, repoOverride string, interactive, requireStrongConfirm bool) (ResolvedCredentials, error) {
	merged := &Config{
		Repository: RepositoryConfig{
			URI:             target.URI,
			PasswordCommand: target.PasswordCommand,
			PasswordFile:    target.PasswordFile,
			EnvFile:         target.EnvFile,
		},
	}
	if cfg != nil {
		if merged.Repository.URI == "" {
			merged.Repository.URI = cfg.Repository.URI
		}
		if merged.Repository.PasswordCommand == "" {
			merged.Repository.PasswordCommand = cfg.Repository.PasswordCommand
		}
		if merged.Repository.PasswordFile == "" {
			merged.Repository.PasswordFile = cfg.Repository.PasswordFile
		}
		if merged.Repository.EnvFile == "" {
			merged.Repository.EnvFile = cfg.Repository.EnvFile
		}
	}
	if requireStrongConfirm {
		return resolveCredentialsWithOptions(merged, repoOverride, interactive, true, os.Stderr, defaultPromptCustomPassword)
	}
	return resolveCredentialsWithPrompter(merged, repoOverride, interactive, os.Stderr, defaultPromptPassword)
}

// SecretResolution describes how an SMB or auxiliary secret is provided.
type SecretResolution struct {
	Value   string
	Command string
	Source  string
}

// ResolveSMBPassword resolves the SMB password using precedence:
// LUR_SMB_PASSWORD -> LUR_SMB_PASSWORD_FILE (0600) -> LUR_SMB_PASSWORD_COMMAND ->
// smb.PasswordCommand -> smb.PasswordFile (0600) -> interactive TTY prompt.
func ResolveSMBPassword(smb *SMBConfig, interactive bool) (SecretResolution, error) {
	return resolveSMBPasswordWithPrompter(smb, interactive, os.Stderr, defaultPromptCustomPassword)
}

type customPasswordPrompter func(w io.Writer, prompt string) (string, error)
type passwordPrompter func(w io.Writer) (string, error)

func resolveSMBPasswordWithPrompter(
	smb *SMBConfig,
	interactive bool,
	promptOut io.Writer,
	prompter customPasswordPrompter,
) (SecretResolution, error) {
	if v := os.Getenv("LUR_SMB_PASSWORD"); v != "" {
		return SecretResolution{Value: v, Source: "env:LUR_SMB_PASSWORD"}, nil
	}
	if p := os.Getenv("LUR_SMB_PASSWORD_FILE"); p != "" {
		val, err := readStrictSecretFile(p)
		if err != nil {
			return SecretResolution{}, err
		}
		return SecretResolution{Value: val, Source: "env:LUR_SMB_PASSWORD_FILE"}, nil
	}
	if cmd := os.Getenv("LUR_SMB_PASSWORD_COMMAND"); strings.TrimSpace(cmd) != "" {
		return SecretResolution{Command: cmd, Source: "env:LUR_SMB_PASSWORD_COMMAND"}, nil
	}
	if smb != nil {
		if strings.TrimSpace(smb.PasswordCommand) != "" {
			return SecretResolution{Command: smb.PasswordCommand, Source: "config:smb.password_command"}, nil
		}
		if strings.TrimSpace(smb.PasswordFile) != "" {
			val, err := readStrictSecretFile(smb.PasswordFile)
			if err != nil {
				return SecretResolution{}, err
			}
			return SecretResolution{Value: val, Source: "config:smb.password_file"}, nil
		}
	}
	if interactive {
		targetLabel := "SMB share"
		if smb != nil && smb.Host != "" {
			if smb.User != "" {
				targetLabel = fmt.Sprintf("%s@%s", smb.User, smb.Host)
			} else {
				targetLabel = smb.Host
			}
		}
		pw, err := prompter(promptOut, fmt.Sprintf("Enter SMB password for %s: ", targetLabel))
		if err != nil {
			return SecretResolution{}, err
		}
		return SecretResolution{Value: pw, Source: "interactive_prompt"}, nil
	}
	return SecretResolution{}, errors.New("no SMB password configured (set LUR_SMB_PASSWORD*, smb.password_command, or smb.password_file)")
}

func readStrictSecretFile(path string) (string, error) {
	if err := checkStrictFilePerm(path); err != nil {
		return "", err
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read secret file %s: %w", path, err)
	}
	return strings.TrimRight(string(b), "\r\n"), nil
}

func resolveCredentialsWithPrompter(
	cfg *Config,
	repoOverride string,
	interactive bool,
	promptOut io.Writer,
	prompter passwordPrompter,
) (ResolvedCredentials, error) {
	return resolveCredentialsWithOptions(cfg, repoOverride, interactive, false, promptOut, func(w io.Writer, _ string) (string, error) {
		return prompter(w)
	})
}

func resolveCredentialsWithOptions(
	cfg *Config,
	repoOverride string,
	interactive bool,
	requireStrongConfirm bool,
	promptOut io.Writer,
	prompter customPasswordPrompter,
) (ResolvedCredentials, error) {
	var res ResolvedCredentials

	if cfg != nil && cfg.Repository.EnvFile != "" {
		envVars, err := loadSecureEnvFile(cfg.Repository.EnvFile)
		if err != nil {
			return res, err
		}
		res.Env = append(res.Env, envVars...)
	}

	repo := strings.TrimSpace(repoOverride)
	if repo == "" {
		repo = strings.TrimSpace(os.Getenv("RESTIC_REPOSITORY"))
	}
	if repo == "" {
		if v, ok := findEnvValue(res.Env, "RESTIC_REPOSITORY"); ok {
			repo = strings.TrimSpace(v)
		}
	}
	if repo == "" && cfg != nil {
		repo = strings.TrimSpace(cfg.Repository.URI)
	}
	if repo == "" {
		return res, errors.New("repository URI is not configured (set --repo, RESTIC_REPOSITORY, or repository.uri/targets in lur.yaml)")
	}
	res.Repository = repo
	res.Env = append(res.Env, "RESTIC_REPOSITORY="+repo)

	// 1. Explicit environment variables in current process or env_file
	for _, key := range []string{"RESTIC_PASSWORD", "RESTIC_PASSWORD_FILE", "RESTIC_PASSWORD_COMMAND"} {
		if v := os.Getenv(key); v != "" {
			if key == "RESTIC_PASSWORD_FILE" {
				if err := checkStrictFilePerm(v); err != nil {
					return res, err
				}
			}
			res.Source = "env:" + key
			return res, nil
		}
		if v, ok := findEnvValue(res.Env, key); ok && v != "" {
			if key == "RESTIC_PASSWORD_FILE" {
				if err := checkStrictFilePerm(v); err != nil {
					return res, err
				}
			}
			res.Source = "env_file:" + key
			return res, nil
		}
	}

	// 2. password_command from config
	if cfg != nil && strings.TrimSpace(cfg.Repository.PasswordCommand) != "" {
		res.Env = append(res.Env, "RESTIC_PASSWORD_COMMAND="+cfg.Repository.PasswordCommand)
		res.Source = "config:password_command"
		return res, nil
	}

	// 3. password_file from config (strictly 0600 or 0400)
	if cfg != nil && strings.TrimSpace(cfg.Repository.PasswordFile) != "" {
		if err := checkStrictFilePerm(cfg.Repository.PasswordFile); err != nil {
			return res, err
		}
		res.Env = append(res.Env, "RESTIC_PASSWORD_FILE="+cfg.Repository.PasswordFile)
		res.Source = "config:password_file"
		return res, nil
	}

	// 4. Interactive TTY prompt fallback
	if interactive {
		prompt := "Enter repository password: "
		if requireStrongConfirm {
			prompt = fmt.Sprintf("Enter new repository password (min %d chars): ", MinNewPasswordLength)
		}
		pw, err := prompter(promptOut, prompt)
		if err != nil {
			return res, err
		}
		if pw == "" {
			return res, errors.New("empty repository password provided")
		}
		if requireStrongConfirm {
			if len([]rune(pw)) < MinNewPasswordLength {
				return res, fmt.Errorf("repository password must be at least %d characters long", MinNewPasswordLength)
			}
			confirm, err := prompter(promptOut, "Confirm repository password: ")
			if err != nil {
				return res, err
			}
			if confirm != pw {
				return res, errors.New("repository passwords do not match")
			}
		}
		res.Env = append(res.Env, "RESTIC_PASSWORD="+pw)
		res.Source = "interactive_prompt"
		return res, nil
	}

	return res, errors.New("no repository password configured (set RESTIC_PASSWORD*, password_command, or password_file)")
}

func defaultPromptPassword(w io.Writer) (string, error) {
	return defaultPromptCustomPassword(w, "Enter repository password: ")
}

func defaultPromptCustomPassword(w io.Writer, prompt string) (string, error) {
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		return "", errors.New("cannot prompt for password: stdin is not a terminal")
	}
	_, _ = fmt.Fprint(w, prompt)
	pwBytes, err := term.ReadPassword(fd)
	_, _ = fmt.Fprintln(w)
	if err != nil {
		return "", fmt.Errorf("read password: %w", err)
	}
	return string(pwBytes), nil
}

// CheckStrictFilePerm verifies that path is a regular file with no group/other permissions (0600/0400).
func CheckStrictFilePerm(path string) error {
	return checkStrictFilePerm(path)
}

func checkStrictFilePerm(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("stat secret file %s: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("secret file %s must be a regular file", path)
	}
	perm := info.Mode().Perm()
	if perm&0o077 != 0 {
		return fmt.Errorf("insecure permissions %04o on %s (must not be accessible to group/others; run chmod 0600 %s)", perm, path, path)
	}
	return nil
}

func loadSecureEnvFile(path string) ([]string, error) {
	if err := checkStrictFilePerm(path); err != nil {
		return nil, err
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open env_file %s: %w", path, err)
	}
	defer f.Close()

	var vars []string
	scanner := bufio.NewScanner(f)
	lineNo := 0
	for scanner.Scan() {
		lineNo++
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			return nil, fmt.Errorf("invalid line %d in env_file %s: expected KEY=VALUE", lineNo, path)
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		v = stripQuotes(v)
		if k == "" {
			return nil, fmt.Errorf("empty key at line %d in env_file %s", lineNo, path)
		}
		vars = append(vars, k+"="+v)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("read env_file %s: %w", path, err)
	}
	return vars, nil
}

func stripQuotes(s string) string {
	if len(s) >= 2 {
		if (s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'') {
			return s[1 : len(s)-1]
		}
	}
	return s
}

func findEnvValue(env []string, key string) (string, bool) {
	prefix := key + "="
	for _, kv := range env {
		if strings.HasPrefix(kv, prefix) {
			return strings.TrimPrefix(kv, prefix), true
		}
	}
	return "", false
}
