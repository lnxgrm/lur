package inspect

import (
	"path/filepath"
	"sort"
	"strings"

	"github.com/lnxgrm/lur/internal/engine"
)

// BucketStat aggregates byte usage and file count for a directory bucket.
type BucketStat struct {
	Path  string
	Bytes uint64
	Files uint64
	Share float64
}

// UsageReport holds aggregated directory usage and optional largest files under BaseDir.
type UsageReport struct {
	BaseDir      string
	Depth        int
	TotalBytes   uint64
	TotalFiles   uint64
	Buckets      []BucketStat
	OtherCount   int
	OtherBytes   uint64
	OtherFiles   uint64
	LargestFiles []engine.FileEntry
}

// AnalyzeUsage aggregates snapshot FileEntry sizes by directory bucket up to depth.
func AnalyzeUsage(entries []engine.FileEntry, baseDir string, depth int, topN int, largestFilesN int) UsageReport {
	if depth < 1 {
		depth = 1
	}

	cleanBase := filepath.ToSlash(filepath.Clean(baseDir))
	basePrefix := strings.TrimRight(cleanBase, "/") + "/"

	report := UsageReport{
		BaseDir: cleanBase,
		Depth:   depth,
	}

	bucketBytes := make(map[string]uint64)
	bucketFiles := make(map[string]uint64)
	var allFiles []engine.FileEntry

	for _, e := range entries {
		p := filepath.ToSlash(filepath.Clean(e.Path))
		if !strings.HasPrefix(p, basePrefix) {
			continue
		}
		rel := strings.TrimPrefix(p, basePrefix)
		if rel == "" {
			continue
		}

		report.TotalBytes += e.Size
		report.TotalFiles++

		parts := strings.Split(rel, "/")
		dirParts := parts[:len(parts)-1]
		key := "(top-level files)"
		if len(dirParts) > 0 {
			limit := depth
			if len(dirParts) < limit {
				limit = len(dirParts)
			}
			key = strings.Join(dirParts[:limit], "/")
		}

		bucketBytes[key] += e.Size
		bucketFiles[key]++

		if largestFilesN > 0 {
			allFiles = append(allFiles, engine.FileEntry{
				Path: rel,
				Size: e.Size,
			})
		}
	}

	buckets := make([]BucketStat, 0, len(bucketBytes))
	for k, b := range bucketBytes {
		share := 0.0
		if report.TotalBytes > 0 {
			share = float64(b) * 100.0 / float64(report.TotalBytes)
		}
		buckets = append(buckets, BucketStat{
			Path:  k,
			Bytes: b,
			Files: bucketFiles[k],
			Share: share,
		})
	}

	sort.Slice(buckets, func(i, j int) bool {
		if buckets[i].Bytes != buckets[j].Bytes {
			return buckets[i].Bytes > buckets[j].Bytes
		}
		return buckets[i].Path < buckets[j].Path
	})

	if topN > 0 && len(buckets) > topN {
		for _, rem := range buckets[topN:] {
			report.OtherCount++
			report.OtherBytes += rem.Bytes
			report.OtherFiles += rem.Files
		}
		buckets = buckets[:topN]
	}
	report.Buckets = buckets

	if largestFilesN > 0 && len(allFiles) > 0 {
		sort.Slice(allFiles, func(i, j int) bool {
			if allFiles[i].Size != allFiles[j].Size {
				return allFiles[i].Size > allFiles[j].Size
			}
			return allFiles[i].Path < allFiles[j].Path
		})
		if len(allFiles) > largestFilesN {
			allFiles = allFiles[:largestFilesN]
		}
		report.LargestFiles = allFiles
	}

	return report
}
