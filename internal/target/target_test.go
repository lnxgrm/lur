package target

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/lnxgrm/lur/internal/config"
	"github.com/lnxgrm/lur/internal/execx"
)

func TestParseSMBURI(t *testing.T) {
	smb, err := ParseSMBURI("smb://WORKGROUP;alice@nas.local:1445/backups/fedora/lur-repo/")
	if err != nil {
		t.Fatalf("ParseSMBURI failed: %v", err)
	}
	if smb.Domain != "WORKGROUP" || smb.User != "alice" || smb.Host != "nas.local" || smb.Port != 1445 {
		t.Errorf("unexpected parsed SMB fields: %+v", smb)
	}
	if smb.Share != "backups" || smb.Path != "fedora/lur-repo" {
		t.Errorf("unexpected share/path: %+v", smb)
	}

	if _, err := ParseSMBURI("http://nas/backups"); err == nil {
		t.Fatal("expected error for non-smb scheme")
	}
	if _, err := ParseSMBURI("smb://nas"); err == nil {
		t.Fatal("expected error for missing share")
	}
}

func TestResolveSMBRuntime(t *testing.T) {
	t.Setenv("RESTIC_REPOSITORY", "")
	t.Setenv("RESTIC_PASSWORD", "repo-pw")
	t.Setenv("LUR_SMB_PASSWORD", "")
	t.Setenv("LUR_SMB_PASSWORD_FILE", "")
	t.Setenv("LUR_SMB_PASSWORD_COMMAND", "")

	mock := execx.NewMockRunner()
	mock.Paths["rclone"] = "/usr/bin/rclone"
	var obscuredInput string
	mock.Handler = func(_ context.Context, spec execx.CmdSpec) (execx.CmdResult, error) {
		switch spec.Name {
		case "sh":
			return execx.CmdResult{Stdout: "smb-plain-secret\n"}, nil
		case "rclone":
			if len(spec.Args) == 2 && spec.Args[0] == "obscure" && spec.Args[1] == "-" {
				b := make([]byte, 64)
				n, _ := spec.Stdin.Read(b)
				obscuredInput = string(b[:n])
				return execx.CmdResult{Stdout: "OBSCURED_VALUE\n"}, nil
			}
		}
		return execx.CmdResult{}, nil
	}

	cfg := config.DefaultConfig("")
	nt := config.NamedTarget{
		Name: "nas",
		Target: config.TargetConfig{
			Type:    config.TargetSMB,
			Profile: config.ProfileFull,
			SMB: &config.SMBConfig{
				Host:            "nas.local",
				Share:           "backups",
				Path:            "lur-repo",
				User:            "alice",
				PasswordCommand: "secret-tool lookup service smb",
			},
		},
	}

	rt, err := ResolveRuntime(context.Background(), mock, cfg, nt, false)
	if err != nil {
		t.Fatalf("ResolveRuntime failed: %v", err)
	}
	if rt.RepositoryURI != "rclone:lursmb:backups/lur-repo" {
		t.Errorf("unexpected repository URI: %q", rt.RepositoryURI)
	}
	if strings.TrimSpace(obscuredInput) != "smb-plain-secret" {
		t.Errorf("expected plaintext SMB password piped via stdin, got %q", obscuredInput)
	}
	if !slices.Contains(rt.Env, "RCLONE_CONFIG_LURSMB_PASS=OBSCURED_VALUE") {
		t.Errorf("expected obscured pass env, got %v", rt.Env)
	}
	if !slices.Contains(rt.Env, "RCLONE_CONFIG_LURSMB_TYPE=smb") {
		t.Errorf("expected RCLONE_CONFIG_LURSMB_TYPE=smb, got %v", rt.Env)
	}
	if rt.ReadConcurrency != 4 {
		t.Errorf("expected ReadConcurrency=4, got %d", rt.ReadConcurrency)
	}
	for _, wantOpt := range []string{"rclone.connections=12", "--compression", "auto", "--pack-size", "32"} {
		if !slices.Contains(rt.ExtraResticOptions, wantOpt) {
			t.Errorf("missing SMB performance option %q in %v", wantOpt, rt.ExtraResticOptions)
		}
	}
}

func TestResolveGDriveRuntimeAndStrictPerms(t *testing.T) {
	t.Setenv("RESTIC_PASSWORD", "repo-pw")

	dir := t.TempDir()
	rcloneConf := filepath.Join(dir, "rclone.conf")
	if err := os.WriteFile(rcloneConf, []byte("[lur_gdrive]\ntype = drive\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	mock := execx.NewMockRunner()
	mock.Paths["rclone"] = "/usr/bin/rclone"

	cfg := config.DefaultConfig("")
	nt := config.NamedTarget{
		Name: "gdrive",
		Target: config.TargetConfig{
			Type:    config.TargetGDrive,
			Profile: config.ProfileEssentials,
			GDrive: &config.GDriveConfig{
				Path:             "Backups/lur",
				RcloneConfigPath: rcloneConf,
			},
		},
	}

	if _, err := ResolveRuntime(context.Background(), mock, cfg, nt, false); err == nil || !strings.Contains(err.Error(), "insecure permissions") {
		t.Fatalf("expected 0600 error for rclone.conf, got %v", err)
	}

	if err := os.Chmod(rcloneConf, 0o600); err != nil {
		t.Fatal(err)
	}

	rt, err := ResolveRuntime(context.Background(), mock, cfg, nt, false)
	if err != nil {
		t.Fatalf("ResolveRuntime failed: %v", err)
	}
	if rt.RepositoryURI != "rclone:lur_gdrive:Backups/lur" {
		t.Errorf("unexpected repository URI: %q", rt.RepositoryURI)
	}
	if !slices.Contains(rt.Env, "RCLONE_CONFIG="+rcloneConf) {
		t.Errorf("expected RCLONE_CONFIG env, got %v", rt.Env)
	}
	wantOpts := []string{
		"-o", "rclone.args=serve restic --stdio --tpslimit=8 --drive-chunk-size=64M --fast-list",
		"-o", "rclone.connections=8",
		"--compression", "max",
		"--pack-size", "32",
	}
	if !slices.Equal(rt.ExtraResticOptions, wantOpts) {
		t.Errorf("unexpected ExtraResticOptions:\n got: %v\nwant: %v", rt.ExtraResticOptions, wantOpts)
	}
}
