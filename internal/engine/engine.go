package engine

import (
	"context"
	"time"

	"github.com/lnxgrm/lur/internal/progress"
)

// SnapshotSummary captures restic snapshot summary metrics stored in repository metadata.
type SnapshotSummary struct {
	FilesNew            uint64 `json:"files_new"`
	FilesChanged        uint64 `json:"files_changed"`
	FilesUnmodified     uint64 `json:"files_unmodified"`
	TotalFilesProcessed uint64 `json:"total_files_processed"`
	TotalBytesProcessed uint64 `json:"total_bytes_processed"`
	DataAdded           uint64 `json:"data_added"`
	DataAddedPacked     uint64 `json:"data_added_packed"`
}

// Snapshot represents a backup snapshot stored in the repository.
type Snapshot struct {
	ID       string           `json:"id"`
	ShortID  string           `json:"short_id"`
	Time     time.Time        `json:"time"`
	Hostname string           `json:"hostname"`
	Username string           `json:"username"`
	Paths    []string         `json:"paths"`
	Tags     []string         `json:"tags"`
	Summary  *SnapshotSummary `json:"summary,omitempty"`
}

// FileEntry represents a file path and uncompressed byte size inside a snapshot.
type FileEntry struct {
	Path string
	Size uint64
}

// RepoStats holds deduplicated/compressed size metrics returned by restic stats.
type RepoStats struct {
	TotalSize              uint64  `json:"total_size"`
	TotalUncompressedSize  uint64  `json:"total_uncompressed_size"`
	CompressionRatio       float64 `json:"compression_ratio"`
	CompressionSpaceSaving float64 `json:"compression_space_saving"`
	TotalBlobCount         uint64  `json:"total_blob_count"`
	TotalFileCount         uint64  `json:"total_file_count"`
	SnapshotsCount         uint64  `json:"snapshots_count"`
}

// BackupOpts configures a backup operation.
type BackupOpts struct {
	Paths            []string
	ExcludePatterns  []string
	ExcludeCaches    bool
	ExcludeIfPresent string
	Tags             []string
	DryRun           bool
	ReadConcurrency  int
	OnProgress       func(progress.Event)
}

// BackupSummary captures metrics from a completed backup.
type BackupSummary struct {
	SnapshotID          string `json:"snapshot_id"`
	FilesNew            int    `json:"files_new"`
	FilesChanged        int    `json:"files_changed"`
	FilesUnmodified     int    `json:"files_unmodified"`
	DirsNew             int    `json:"dirs_new"`
	DirsChanged         int    `json:"dirs_changed"`
	TotalFilesProcessed int    `json:"total_files_processed"`
	TotalBytesProcessed uint64 `json:"total_bytes_processed"`
	DataAdded           uint64 `json:"data_added"`
	DryRun              bool   `json:"dry_run"`
}

// RestoreOpts configures a snapshot restore operation.
type RestoreOpts struct {
	SnapshotID string
	TargetDir  string
	Includes   []string
	DryRun     bool
	OnProgress func(progress.Event)
}

// RetentionPolicy configures snapshot pruning.
type RetentionPolicy struct {
	KeepDaily   int
	KeepWeekly  int
	KeepMonthly int
	Prune       bool
	DryRun      bool
}

// ForgetResult captures high-level retention results.
type ForgetResult struct {
	RemovedSnapshots int
	RawOutput        string
}

// RepoCryptoInfo captures repository format and encryption metadata from restic.
type RepoCryptoInfo struct {
	Version         int    `json:"version"`
	ID              string `json:"id"`
	ChunkerPoly     string `json:"chunker_polynomial,omitempty"`
	Cipher          string
	KDF             string
	KeyCount        int
	EncryptionValid bool
}

// BackupEngine abstracts the underlying deduplicating backup tool.
type BackupEngine interface {
	CheckBinary(ctx context.Context) (string, error)
	Init(ctx context.Context) (bool, error)
	CryptoInfo(ctx context.Context) (RepoCryptoInfo, error)
	Backup(ctx context.Context, opts BackupOpts) (BackupSummary, error)
	Snapshots(ctx context.Context) ([]Snapshot, error)
	DumpFile(ctx context.Context, snapshotID, absPath string) ([]byte, error)
	ListFiles(ctx context.Context, snapshotID, subPath string) ([]string, error)
	ListFileEntries(ctx context.Context, snapshotID, subPath string) ([]FileEntry, error)
	Stats(ctx context.Context, snapshotID, mode string) (RepoStats, error)
	Restore(ctx context.Context, opts RestoreOpts) error
	Forget(ctx context.Context, policy RetentionPolicy) (ForgetResult, error)
}
