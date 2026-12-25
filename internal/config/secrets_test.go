package config

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestResolveCredentialsStrictPermissions(t *testing.T) {
	dir := t.TempDir()
	pwFile := filepath.Join(dir, "repo.pass")
	if err := os.WriteFile(pwFile, []byte("secret-value\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := DefaultConfig("/tmp/repo")
	cfg.Repository.PasswordFile = pwFile

	t.Setenv("RESTIC_REPOSITORY", "")
	t.Setenv("RESTIC_PASSWORD", "")
	t.Setenv("RESTIC_PASSWORD_FILE", "")
	t.Setenv("RESTIC_PASSWORD_COMMAND", "")

	_, err := ResolveCredentials(cfg, "", false)
	if err == nil || !strings.Contains(err.Error(), "insecure permissions") {
		t.Fatalf("expected insecure permissions error, got %v", err)
	}
	if err != nil && strings.Contains(err.Error(), "secret-value") {
		t.Fatalf("password leaked in error message")
	}

	if err := os.Chmod(pwFile, 0o600); err != nil {
		t.Fatal(err)
	}
	creds, err := ResolveCredentials(cfg, "", false)
	if err != nil {
		t.Fatalf("expected success with 0600 password file, got %v", err)
	}
	if creds.Source != "config:password_file" {
		t.Errorf("unexpected source: %q", creds.Source)
	}
	if !slices.Contains(creds.Env, "RESTIC_PASSWORD_FILE="+pwFile) {
		t.Errorf("expected RESTIC_PASSWORD_FILE in env, got %v", creds.Env)
	}
}

func TestResolveCredentialsPrecedenceAndInteractive(t *testing.T) {
	cfg := DefaultConfig("/tmp/repo")
	cfg.Repository.PasswordCommand = "echo my-pw"

	t.Setenv("RESTIC_REPOSITORY", "")
	t.Setenv("RESTIC_PASSWORD", "")
	t.Setenv("RESTIC_PASSWORD_FILE", "")
	t.Setenv("RESTIC_PASSWORD_COMMAND", "")

	creds, err := ResolveCredentials(cfg, "/tmp/override", false)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if creds.Repository != "/tmp/override" {
		t.Errorf("expected repo override, got %q", creds.Repository)
	}
	if creds.Source != "config:password_command" {
		t.Errorf("expected password_command, got %q", creds.Source)
	}

	// Interactive prompt fallback when no password is configured
	cfgNoPw := DefaultConfig("/tmp/repo")
	var out bytes.Buffer
	creds, err = resolveCredentialsWithPrompter(cfgNoPw, "", true, &out, func(_ io.Writer) (string, error) {
		return "typed-pass", nil
	})
	if err != nil {
		t.Fatalf("unexpected error on interactive prompt: %v", err)
	}
	if creds.Source != "interactive_prompt" {
		t.Errorf("unexpected source: %q", creds.Source)
	}
	if !slices.Contains(creds.Env, "RESTIC_PASSWORD=typed-pass") {
		t.Errorf("expected RESTIC_PASSWORD in subprocess env")
	}

	// Init interactive prompt enforces MinNewPasswordLength and confirmation
	if _, err := resolveCredentialsWithOptions(cfgNoPw, "", true, true, &out, func(_ io.Writer, _ string) (string, error) {
		return "short", nil
	}); err == nil || !strings.Contains(err.Error(), "at least 12 characters") {
		t.Fatalf("expected min length error for short init password, got %v", err)
	}

	answers := []string{"strong-passphrase-123", "mismatch-passphrase-123"}
	idx := 0
	if _, err := resolveCredentialsWithOptions(cfgNoPw, "", true, true, &out, func(_ io.Writer, _ string) (string, error) {
		v := answers[idx]
		idx++
		return v, nil
	}); err == nil || !strings.Contains(err.Error(), "do not match") {
		t.Fatalf("expected mismatch error on init confirmation, got %v", err)
	}

	answers = []string{"strong-passphrase-123", "strong-passphrase-123"}
	idx = 0
	initCreds, err := resolveCredentialsWithOptions(cfgNoPw, "", true, true, &out, func(_ io.Writer, _ string) (string, error) {
		v := answers[idx]
		idx++
		return v, nil
	})
	if err != nil {
		t.Fatalf("expected strong matching init password to succeed, got %v", err)
	}
	if !slices.Contains(initCreds.Env, "RESTIC_PASSWORD=strong-passphrase-123") {
		t.Errorf("expected confirmed RESTIC_PASSWORD in init creds")
	}
}

func TestResolveSMBPasswordPrecedenceAndPermissions(t *testing.T) {
	dir := t.TempDir()
	pwFile := filepath.Join(dir, "smb.pass")
	if err := os.WriteFile(pwFile, []byte("smb-secret\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	t.Setenv("LUR_SMB_PASSWORD", "")
	t.Setenv("LUR_SMB_PASSWORD_FILE", "")
	t.Setenv("LUR_SMB_PASSWORD_COMMAND", "")

	smb := &SMBConfig{
		Host:         "nas.local",
		Share:        "backups",
		User:         "alice",
		PasswordFile: pwFile,
	}

	if _, err := ResolveSMBPassword(smb, false); err == nil || !strings.Contains(err.Error(), "insecure permissions") {
		t.Fatalf("expected 0600 error for SMB password_file, got %v", err)
	}
	if err := os.Chmod(pwFile, 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := ResolveSMBPassword(smb, false)
	if err != nil || res.Value != "smb-secret" || res.Source != "config:smb.password_file" {
		t.Fatalf("unexpected SMB password file resolution: %+v err=%v", res, err)
	}

	// password_command takes precedence over password_file
	smb.PasswordCommand = "secret-tool lookup service smb"
	res, err = ResolveSMBPassword(smb, false)
	if err != nil || res.Command != "secret-tool lookup service smb" {
		t.Fatalf("unexpected SMB password command resolution: %+v err=%v", res, err)
	}

	// LUR_SMB_PASSWORD env takes top precedence
	t.Setenv("LUR_SMB_PASSWORD", "env-smb-pass")
	res, err = ResolveSMBPassword(smb, false)
	if err != nil || res.Value != "env-smb-pass" {
		t.Fatalf("expected env override, got %+v err=%v", res, err)
	}
}
