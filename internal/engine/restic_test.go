package engine

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/lnxgrm/lur/internal/execx"
	"github.com/lnxgrm/lur/internal/progress"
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

func TestJSONLineWriterStreamsBackupAndRestoreStatus(t *testing.T) {
	var backupEvents []progress.Event
	bw := &jsonLineWriter{
		onLine: func(line string) {
			handleResticBackupStatusLine(line, func(ev progress.Event) {
				backupEvents = append(backupEvents, ev)
			})
		},
	}

	chunk1 := `{"message_type":"status","seconds_elapsed":4,"seconds_remaining":12,"percent_done":0.25,"total_files":100,"files_done":25,"total_bytes":4096,`
	chunk2 := `"bytes_done":1024,"current_files":["/home/user/docs/a.txt"]}` + "\n" + `{"message_type":"summary","files_new":100}` + "\n"
	_, _ = bw.Write([]byte(chunk1))
	if len(backupEvents) != 0 {
		t.Fatalf("expected no event before newline, got %d", len(backupEvents))
	}
	_, _ = bw.Write([]byte(chunk2))
	bw.Flush()

	if len(backupEvents) != 1 {
		t.Fatalf("expected 1 backup status event, got %d", len(backupEvents))
	}
	ev := backupEvents[0]
	if ev.Percent != 0.25 || ev.BytesDone != 1024 || ev.TotalBytes != 4096 || ev.FilesDone != 25 || ev.SecondsRemaining != 12 || ev.CurrentItem != "/home/user/docs/a.txt" {
		t.Errorf("unexpected backup event: %+v", ev)
	}

	var restoreEvents []progress.Event
	rw := &jsonLineWriter{
		onLine: func(line string) {
			handleResticRestoreStatusLine(line, func(ev progress.Event) {
				restoreEvents = append(restoreEvents, ev)
			})
		},
	}
	_, _ = rw.Write([]byte(`{"message_type":"status","seconds_elapsed":3,"percent_done":0.6,"total_files":50,"files_restored":30,"total_bytes":2000,"bytes_restored":1200}`))
	rw.Flush()
	if len(restoreEvents) != 1 {
		t.Fatalf("expected 1 restore status event, got %d", len(restoreEvents))
	}
	rev := restoreEvents[0]
	if rev.Percent != 0.6 || rev.BytesDone != 1200 || rev.TotalBytes != 2000 || rev.FilesDone != 30 || rev.TotalFiles != 50 || rev.SecondsElapsed != 3 {
		t.Errorf("unexpected restore event: %+v", rev)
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
		ReadConcurrency: 4,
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
	if snaps[0].Summary == nil || snaps[0].Summary.TotalBytesProcessed == 0 {
		t.Errorf("expected populated snapshot summary, got %+v", snaps[0].Summary)
	}

	entries, err := eng.ListFileEntries(ctx, snaps[0].ID, srcDir)
	if err != nil {
		t.Fatalf("ListFileEntries failed: %v", err)
	}
	wantPath := filepath.Join(srcDir, "sub", "hello.txt")
	foundEntry := false
	for _, e := range entries {
		if e.Path == wantPath && e.Size == uint64(len("hello-lur")) {
			foundEntry = true
		}
	}
	if !foundEntry {
		t.Errorf("expected entry %q with size %d in %+v", wantPath, len("hello-lur"), entries)
	}

	snapStats, err := eng.Stats(ctx, snaps[0].ID, "raw-data")
	if err != nil || snapStats.TotalSize == 0 {
		t.Fatalf("snapshot Stats failed: stats=%+v err=%v", snapStats, err)
	}
	repoStats, err := eng.Stats(ctx, "", "raw-data")
	if err != nil || repoStats.SnapshotsCount < 1 || repoStats.TotalSize == 0 {
		t.Fatalf("repo Stats failed: stats=%+v err=%v", repoStats, err)
	}

	cryptoInfo, err := eng.CryptoInfo(ctx)
	if err != nil {
		t.Fatalf("CryptoInfo failed: %v", err)
	}
	if !cryptoInfo.EncryptionValid || cryptoInfo.Version < 2 || cryptoInfo.KeyCount < 1 || cryptoInfo.ID == "" {
		t.Errorf("unexpected RepoCryptoInfo: %+v", cryptoInfo)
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
