package engine

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/lnxgrm/lur/internal/execx"
)

func TestParseResticBackupOutput(t *testing.T) {
	ndjson := `{"message_type":"status","percent_done":0.5}
{"message_type":"summary","files_new":12,"files_changed":3,"files_unmodified":100,"dirs_new":2,"dirs_changed":1,"data_added":4096,"total_files_processed":115,"total_bytes_processed":102400,"snapshot_id":"abcdef123456"}`

	sum, err := parseResticBackupOutput(ndjson)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if sum.SnapshotID != "abcdef123456" {
		t.Errorf("unexpected SnapshotID: %q", sum.SnapshotID)
	}
	if sum.FilesNew != 12 || sum.FilesChanged != 3 || sum.DataAdded != 4096 {
		t.Errorf("unexpected summary fields: %+v", sum)
	}
}

func TestResticRealIntegration(t *testing.T) {
	if _, err := exec.LookPath("restic"); err != nil {
		t.Skip("restic binary not available in PATH; skipping real restic integration test")
	}

	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "repo")
	srcDir := filepath.Join(tmp, "src")
	restoreDir := filepath.Join(tmp, "restore")

	if err := os.MkdirAll(filepath.Join(srcDir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(srcDir, ".cache"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "sub", "hello.txt"), []byte("hello-lur"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, ".cache", "skip.bin"), []byte("junk"), 0o644); err != nil {
		t.Fatal(err)
	}

	env := []string{
		"RESTIC_REPOSITORY=" + repoDir,
		"RESTIC_PASSWORD=integration-test-password",
	}
	eng := NewResticEngine(execx.NewOSRunner(), env)
	ctx := context.Background()

	created, err := eng.Init(ctx)
	if err != nil || !created {
		t.Fatalf("Init failed: created=%v err=%v", created, err)
	}
	createdAgain, err := eng.Init(ctx)
	if err != nil || createdAgain {
		t.Fatalf("second Init should be idempotent: created=%v err=%v", createdAgain, err)
	}

	sum, err := eng.Backup(ctx, BackupOpts{
		Paths:           []string{srcDir},
		ExcludePatterns: []string{filepath.Join(srcDir, ".cache/**")},
		Tags:            []string{"lur", "lur:schema=1", "lur:home=" + srcDir},
	})
	if err != nil {
		t.Fatalf("Backup failed: %v", err)
	}
	if sum.SnapshotID == "" {
		t.Fatal("expected non-empty snapshot ID")
	}

	snaps, err := eng.Snapshots(ctx)
	if err != nil {
		t.Fatalf("Snapshots failed: %v", err)
	}
	if len(snaps) != 1 {
		t.Fatalf("expected 1 snapshot, got %d", len(snaps))
	}

	dumped, err := eng.DumpFile(ctx, snaps[0].ID, filepath.Join(srcDir, "sub", "hello.txt"))
	if err != nil {
		t.Fatalf("DumpFile failed: %v", err)
	}
	if string(dumped) != "hello-lur" {
		t.Errorf("unexpected dumped content: %q", string(dumped))
	}

	if err := eng.Restore(ctx, RestoreOpts{
		SnapshotID: snaps[0].ID,
		TargetDir:  restoreDir,
	}); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}

	restoredFile := filepath.Join(restoreDir, srcDir, "sub", "hello.txt")
	got, err := os.ReadFile(restoredFile)
	if err != nil || string(got) != "hello-lur" {
		t.Fatalf("restored file mismatch: got=%q err=%v", string(got), err)
	}
	excludedFile := filepath.Join(restoreDir, srcDir, ".cache", "skip.bin")
	if _, err := os.Stat(excludedFile); !os.IsNotExist(err) {
		t.Fatalf("expected excluded cache file not to exist, got err=%v", err)
	}

	if _, err := eng.Forget(ctx, RetentionPolicy{KeepDaily: 7, Prune: true}); err != nil {
		t.Fatalf("Forget failed: %v", err)
	}
}

func TestResticWithRcloneIntegration(t *testing.T) {
	if _, err := exec.LookPath("restic"); err != nil {
		t.Skip("restic binary not available in PATH")
	}
	if _, err := exec.LookPath("rclone"); err != nil {
		t.Skip("rclone binary not available in PATH")
	}

	tmp := t.TempDir()
	remoteRepoDir := filepath.Join(tmp, "rclone-backed-repo")
	srcDir := filepath.Join(tmp, "src")
	restoreDir := filepath.Join(tmp, "restore")
	rcloneConf := filepath.Join(tmp, "rclone.conf")

	if err := os.MkdirAll(remoteRepoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "cloud.txt"), []byte("via-rclone"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(rcloneConf, []byte("[testlocal]\ntype = local\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	env := []string{
		"RESTIC_REPOSITORY=rclone:testlocal:" + remoteRepoDir,
		"RESTIC_PASSWORD=rclone-integration-pw",
		"RCLONE_CONFIG=" + rcloneConf,
	}
	eng := NewResticEngineWithOptions(execx.NewOSRunner(), env, []string{
		"-o", "rclone.args=serve restic --stdio --tpslimit=10",
	})
	ctx := context.Background()

	if ver, err := eng.CheckRcloneBinary(ctx); err != nil || ver == "" {
		t.Fatalf("CheckRcloneBinary failed: ver=%q err=%v", ver, err)
	}
	created, err := eng.Init(ctx)
	if err != nil || !created {
		t.Fatalf("Init via rclone failed: created=%v err=%v", created, err)
	}
	sum, err := eng.Backup(ctx, BackupOpts{
		Paths: []string{srcDir},
		Tags:  []string{"lur", "lur:target=cloud", "lur:profile=essentials"},
	})
	if err != nil || sum.SnapshotID == "" {
		t.Fatalf("Backup via rclone failed: sum=%+v err=%v", sum, err)
	}
	dumped, err := eng.DumpFile(ctx, sum.SnapshotID, filepath.Join(srcDir, "cloud.txt"))
	if err != nil || string(dumped) != "via-rclone" {
		t.Fatalf("DumpFile via rclone failed: got=%q err=%v", string(dumped), err)
	}
	if err := eng.Restore(ctx, RestoreOpts{
		SnapshotID: sum.SnapshotID,
		TargetDir:  restoreDir,
	}); err != nil {
		t.Fatalf("Restore via rclone failed: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(restoreDir, srcDir, "cloud.txt"))
	if err != nil || string(got) != "via-rclone" {
		t.Fatalf("restored file mismatch: got=%q err=%v", string(got), err)
	}
}
