package restore

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/lnxgrm/lur/internal/config"
	"github.com/lnxgrm/lur/internal/engine"
)

func TestValidateSubPathsAndTags(t *testing.T) {
	got, err := ValidateSubPaths([]string{"Pictures", "Videos/2026/", "Pictures"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !slices.Equal(got, []string{"Pictures", "Videos/2026"}) {
		t.Errorf("unexpected cleaned subpaths: %v", got)
	}

	for _, bad := range []string{"/etc/passwd", "../secret", "Pictures/../../etc", "."} {
		if _, err := ValidateSubPaths([]string{bad}); err == nil {
			t.Errorf("expected error for invalid subpath %q", bad)
		}
	}

	snap := engine.Snapshot{Tags: []string{"lur", "lur:target=nas", "lur:profile=full"}}
	if ExtractTagValue(snap, "lur:target=") != "nas" || ExtractTagValue(snap, "lur:profile=") != "full" {
		t.Errorf("unexpected tag extraction")
	}
}

func TestResolveSnapshotAndExtractSourceHome(t *testing.T) {
	t1 := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	snaps := []engine.Snapshot{
		{ID: "aaaa11112222", ShortID: "aaaa1111", Time: t1, Tags: []string{"lur", "lur:home=/home/old"}},
		{ID: "bbbb33334444", ShortID: "bbbb3333", Time: t2, Tags: []string{"lur", "lur:home=/home/alice"}},
	}

	latest, err := ResolveSnapshot(snaps, "latest")
	if err != nil || latest.ShortID != "bbbb3333" {
		t.Fatalf("expected bbbb3333 for latest, got %+v err=%v", latest, err)
	}
	if got := ExtractSourceHome(latest); got != "/home/alice" {
		t.Errorf("unexpected source home: %q", got)
	}

	byPrefix, err := ResolveSnapshot(snaps, "aaaa")
	if err != nil || byPrefix.ShortID != "aaaa1111" {
		t.Fatalf("expected prefix match aaaa1111, got %+v err=%v", byPrefix, err)
	}
}

func TestApplyStagedHomeDifferentUserAndConflictStrategies(t *testing.T) {
	tmp := t.TempDir()
	sourceHome := "/home/olduser"
	stagingRoot := filepath.Join(tmp, "staging")
	stagedHome := filepath.Join(stagingRoot, "home", "olduser")

	if err := os.MkdirAll(filepath.Join(stagedHome, ".config", "app"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(stagedHome, ".local", "share", "lur", "manifest"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stagedHome, ".bashrc"), []byte("OLDUSER_BASHRC"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stagedHome, ".config", "app", "cfg.toml"), []byte("k=1"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stagedHome, ".local", "share", "lur", "manifest", "manifest.yaml"), []byte("skip"), 0o644); err != nil {
		t.Fatal(err)
	}

	targetHome := filepath.Join(tmp, "target-newuser")
	if err := os.MkdirAll(targetHome, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(targetHome, ".bashrc"), []byte("FRESH_DEFAULT"), 0o644); err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 12, 20, 17, 0, 0, 0, time.UTC)
	stats, err := ApplyStagedHome(stagingRoot, sourceHome, targetHome, config.ConflictBackup, now)
	if err != nil {
		t.Fatalf("ApplyStagedHome failed: %v", err)
	}
	if stats.RestoredFiles != 2 || stats.BackedUpFiles != 1 {
		t.Fatalf("unexpected stats: %+v", stats)
	}

	gotBashrc, err := os.ReadFile(filepath.Join(targetHome, ".bashrc"))
	if err != nil || string(gotBashrc) != "OLDUSER_BASHRC" {
		t.Errorf("expected restored .bashrc, got %q err=%v", string(gotBashrc), err)
	}
	bakBashrc, err := os.ReadFile(filepath.Join(targetHome, ".lur-backup", "20261220-170000", ".bashrc"))
	if err != nil || string(bakBashrc) != "FRESH_DEFAULT" {
		t.Errorf("expected backed-up fresh .bashrc, got %q err=%v", string(bakBashrc), err)
	}
	if rootInfo, err := os.Stat(filepath.Join(targetHome, ".lur-backup")); err != nil || rootInfo.Mode().Perm() != 0o700 {
		t.Errorf("expected 0700 .lur-backup dir, got %v err=%v", rootInfo.Mode().Perm(), err)
	}
	if tsInfo, err := os.Stat(filepath.Join(targetHome, ".lur-backup", "20261220-170000")); err != nil || tsInfo.Mode().Perm() != 0o700 {
		t.Errorf("expected 0700 .lur-backup/<ts> dir, got %v err=%v", tsInfo.Mode().Perm(), err)
	}
	if _, err := os.Stat(filepath.Join(targetHome, ".local", "share", "lur", "manifest", "manifest.yaml")); !os.IsNotExist(err) {
		t.Errorf("manifest staging dir should not be copied into target home")
	}

	// Test conflict skip strategy
	if err := os.MkdirAll(stagedHome, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stagedHome, ".bashrc"), []byte("NEW_OVERWRITE"), 0o644); err != nil {
		t.Fatal(err)
	}
	skipStats, err := ApplyStagedHome(stagingRoot, sourceHome, targetHome, config.ConflictSkip, now)
	if err != nil {
		t.Fatalf("ApplyStagedHome skip failed: %v", err)
	}
	if skipStats.SkippedFiles != 1 {
		t.Errorf("expected 1 skipped file, got %+v", skipStats)
	}
	stillOld, _ := os.ReadFile(filepath.Join(targetHome, ".bashrc"))
	if string(stillOld) != "OLDUSER_BASHRC" {
		t.Errorf("skip strategy modified file: %q", string(stillOld))
	}
}

func TestApplyStagedHomeWithProgressReportsCounts(t *testing.T) {
	tmp := t.TempDir()
	sourceHome := "/home/olduser"
	stagingRoot := filepath.Join(tmp, "staging")
	stagedHome := filepath.Join(stagingRoot, "home", "olduser")

	if err := os.MkdirAll(filepath.Join(stagedHome, "Documents"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stagedHome, "Documents", "a.txt"), []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stagedHome, "Documents", "b.txt"), []byte("b"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stagedHome, ".bashrc"), []byte("c"), 0o644); err != nil {
		t.Fatal(err)
	}

	targetHome := filepath.Join(tmp, "target")
	if err := os.MkdirAll(targetHome, 0o755); err != nil {
		t.Fatal(err)
	}

	var calls int
	var lastDone, lastTotal int
	var lastPath string
	stats, err := ApplyStagedHomeWithProgress(stagingRoot, sourceHome, targetHome, config.ConflictBackup, time.Now(), func(done, total int, rel string) {
		calls++
		lastDone = done
		lastTotal = total
		lastPath = rel
	})
	if err != nil {
		t.Fatalf("ApplyStagedHomeWithProgress failed: %v", err)
	}
	if stats.RestoredFiles != 3 || calls != 3 || lastDone != 3 || lastTotal != 3 || lastPath == "" {
		t.Errorf("unexpected progress counts: stats=%+v calls=%d lastDone=%d lastTotal=%d lastPath=%q", stats, calls, lastDone, lastTotal, lastPath)
	}
}
