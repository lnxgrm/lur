package inspect

import (
	"math"
	"testing"

	"github.com/lnxgrm/lur/internal/engine"
)

func TestAnalyzeUsageDepthRollupAndLargestFiles(t *testing.T) {
	entries := []engine.FileEntry{
		{Path: "/home/alice/.bashrc", Size: 50},
		{Path: "/home/alice/.profile", Size: 50},
		{Path: "/home/alice/.var/app/com.spotify.Client/cache/a.bin", Size: 600},
		{Path: "/home/alice/.var/app/org.mozilla.firefox/data.db", Size: 300},
		{Path: "/home/alice/.config/Code/User/settings.json", Size: 100},
		{Path: "/home/alice/Documents/notes.txt", Size: 200},
		{Path: "/etc/ignored.conf", Size: 9999},
	}

	// Depth 1, top 2 -> .var (900), Documents (200), + 2 other entries (.config=100, top-level=100)
	rep := AnalyzeUsage(entries, "/home/alice", 1, 2, 3)
	if rep.TotalBytes != 1300 || rep.TotalFiles != 6 {
		t.Fatalf("unexpected totals: bytes=%d files=%d", rep.TotalBytes, rep.TotalFiles)
	}
	if len(rep.Buckets) != 2 {
		t.Fatalf("expected 2 buckets with topN=2, got %d", len(rep.Buckets))
	}
	if rep.Buckets[0].Path != ".var" || rep.Buckets[0].Bytes != 900 || rep.Buckets[0].Files != 2 {
		t.Errorf("unexpected bucket[0]: %+v", rep.Buckets[0])
	}
	if rep.Buckets[1].Path != "Documents" || rep.Buckets[1].Bytes != 200 {
		t.Errorf("unexpected bucket[1]: %+v", rep.Buckets[1])
	}
	if rep.OtherCount != 2 || rep.OtherBytes != 200 || rep.OtherFiles != 3 {
		t.Errorf("unexpected other rollup: count=%d bytes=%d files=%d", rep.OtherCount, rep.OtherBytes, rep.OtherFiles)
	}
	if len(rep.LargestFiles) != 3 || rep.LargestFiles[0].Path != ".var/app/com.spotify.Client/cache/a.bin" || rep.LargestFiles[0].Size != 600 {
		t.Errorf("unexpected largest files: %+v", rep.LargestFiles)
	}

	// Depth 2 + drill-down into .var/app
	sub := AnalyzeUsage(entries, "/home/alice/.var/app", 1, 0, 0)
	if sub.TotalBytes != 900 || sub.TotalFiles != 2 {
		t.Fatalf("unexpected drill-down totals: %+v", sub)
	}
	if len(sub.Buckets) != 2 || sub.Buckets[0].Path != "com.spotify.Client" || sub.Buckets[1].Path != "org.mozilla.firefox" {
		t.Errorf("unexpected drill-down buckets: %+v", sub.Buckets)
	}

	// Verify depth=2 from /home/alice splits .var/app vs .config/Code and includes (top-level files)
	d2 := AnalyzeUsage(entries, "/home/alice", 2, 0, 0)
	var sawTopLevel bool
	var shareSum float64
	for _, b := range d2.Buckets {
		shareSum += b.Share
		if b.Path == "(top-level files)" && b.Bytes == 100 && b.Files == 2 {
			sawTopLevel = true
		}
	}
	if !sawTopLevel {
		t.Errorf("expected (top-level files) bucket in %+v", d2.Buckets)
	}
	if math.Abs(shareSum-100.0) > 0.01 {
		t.Errorf("expected shares to sum to 100%%, got %.2f", shareSum)
	}
}
