package engine

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/lnxgrm/lur/internal/execx"
	"github.com/lnxgrm/lur/internal/progress"
)

// ResticEngine implements BackupEngine using the restic CLI.
type ResticEngine struct {
	runner    execx.Runner
	env       []string
	extraOpts []string
}

// NewResticEngine creates a ResticEngine using the given Runner and credential env vars.
func NewResticEngine(runner execx.Runner, env []string) *ResticEngine {
	return NewResticEngineWithOptions(runner, env, nil)
}

// NewResticEngineWithOptions creates a ResticEngine with optional global restic flags (e.g. -o rclone.args=...).
func NewResticEngineWithOptions(runner execx.Runner, env []string, extraOpts []string) *ResticEngine {
	return &ResticEngine{
		runner:    runner,
		env:       append([]string(nil), env...),
		extraOpts: append([]string(nil), extraOpts...),
	}
}

func (r *ResticEngine) withExtraOpts(args ...string) []string {
	out := make([]string, 0, len(r.extraOpts)+len(args))
	out = append(out, r.extraOpts...)
	out = append(out, args...)
	return out
}

// CheckRcloneBinary verifies that rclone is available in PATH and returns its version line.
func (r *ResticEngine) CheckRcloneBinary(ctx context.Context) (string, error) {
	if _, err := r.runner.LookPath("rclone"); err != nil {
		return "", fmt.Errorf("rclone not found in PATH: %w", err)
	}
	res, err := r.runner.Run(ctx, execx.CmdSpec{
		Name: "rclone",
		Args: []string{"version"},
	})
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(strings.Split(res.Stdout, "\n")[0]), nil
}

// CheckBinary verifies that restic is available in PATH and returns its version line.
func (r *ResticEngine) CheckBinary(ctx context.Context) (string, error) {
	if _, err := r.runner.LookPath("restic"); err != nil {
		return "", fmt.Errorf("restic not found in PATH: %w", err)
	}
	res, err := r.runner.Run(ctx, execx.CmdSpec{
		Name: "restic",
		Args: []string{"version"},
	})
	if err != nil {
		return "", err
	}
	line := strings.TrimSpace(strings.Split(res.Stdout, "\n")[0])
	return line, nil
}

// Init checks if the repository exists and initializes it if not.
// Returns true if a new repository was initialized, false if it already existed.
func (r *ResticEngine) Init(ctx context.Context) (bool, error) {
	_, err := r.runner.Run(ctx, execx.CmdSpec{
		Name: "restic",
		Args: r.withExtraOpts("cat", "config"),
		Env:  r.env,
	})
	if err == nil {
		return false, nil
	}

	res, initErr := r.runner.Run(ctx, execx.CmdSpec{
		Name: "restic",
		Args: r.withExtraOpts("init", "--json"),
		Env:  r.env,
	})
	if initErr != nil {
		if strings.Contains(strings.ToLower(res.Stderr), "already initialized") {
			return false, nil
		}
		return false, fmt.Errorf("restic init failed: %w", initErr)
	}
	return true, nil
}

type resticBackupStatusEvent struct {
	MessageType      string   `json:"message_type"`
	SecondsElapsed   uint64   `json:"seconds_elapsed"`
	SecondsRemaining uint64   `json:"seconds_remaining"`
	PercentDone      float64  `json:"percent_done"`
	TotalFiles       uint64   `json:"total_files"`
	FilesDone        uint64   `json:"files_done"`
	TotalBytes       uint64   `json:"total_bytes"`
	BytesDone        uint64   `json:"bytes_done"`
	CurrentFiles     []string `json:"current_files"`
}

type resticRestoreStatusEvent struct {
	MessageType   string  `json:"message_type"`
	SecondsElapsed uint64  `json:"seconds_elapsed"`
	PercentDone   float64 `json:"percent_done"`
	TotalFiles    uint64  `json:"total_files"`
	FilesRestored uint64  `json:"files_restored"`
	TotalBytes    uint64  `json:"total_bytes"`
	BytesRestored uint64  `json:"bytes_restored"`
}

type jsonLineWriter struct {
	buf    []byte
	onLine func(string)
}

func (w *jsonLineWriter) Write(p []byte) (int, error) {
	w.buf = append(w.buf, p...)
	for {
		idx := bytes.IndexByte(w.buf, '\n')
		if idx < 0 {
			break
		}
		line := strings.TrimSpace(string(w.buf[:idx]))
		w.buf = w.buf[idx+1:]
		if line != "" && w.onLine != nil {
			w.onLine(line)
		}
	}
	return len(p), nil
}

func (w *jsonLineWriter) Flush() {
	if len(w.buf) > 0 {
		line := strings.TrimSpace(string(w.buf))
		w.buf = nil
		if line != "" && w.onLine != nil {
			w.onLine(line)
		}
	}
}

func withProgressFPS(env []string) []string {
	out := make([]string, 0, len(env)+1)
	hasFPS := false
	for _, kv := range env {
		if strings.HasPrefix(kv, "RESTIC_PROGRESS_FPS=") {
			hasFPS = true
		}
		out = append(out, kv)
	}
	if !hasFPS {
		out = append(out, "RESTIC_PROGRESS_FPS=2")
	}
	return out
}

func handleResticBackupStatusLine(line string, cb func(progress.Event)) {
	if cb == nil || !strings.HasPrefix(line, "{") {
		return
	}
	var ev resticBackupStatusEvent
	if err := json.Unmarshal([]byte(line), &ev); err != nil || ev.MessageType != "status" {
		return
	}
	item := ""
	if len(ev.CurrentFiles) > 0 {
		item = ev.CurrentFiles[0]
	}
	cb(progress.Event{
		Phase:            "Backup",
		Percent:          ev.PercentDone,
		BytesDone:        ev.BytesDone,
		TotalBytes:       ev.TotalBytes,
		FilesDone:        ev.FilesDone,
		TotalFiles:       ev.TotalFiles,
		SecondsElapsed:   ev.SecondsElapsed,
		SecondsRemaining: ev.SecondsRemaining,
		CurrentItem:      item,
	})
}

func handleResticRestoreStatusLine(line string, cb func(progress.Event)) {
	if cb == nil || !strings.HasPrefix(line, "{") {
		return
	}
	var ev resticRestoreStatusEvent
	if err := json.Unmarshal([]byte(line), &ev); err != nil || ev.MessageType != "status" {
		return
	}
	cb(progress.Event{
		Phase:          "Downloading files",
		Percent:        ev.PercentDone,
		BytesDone:      ev.BytesRestored,
		TotalBytes:     ev.TotalBytes,
		FilesDone:      ev.FilesRestored,
		TotalFiles:     ev.TotalFiles,
		SecondsElapsed: ev.SecondsElapsed,
	})
}

type resticBackupEvent struct {
	MessageType         string `json:"message_type"`
	SnapshotID          string `json:"snapshot_id"`
	FilesNew            int    `json:"files_new"`
	FilesChanged        int    `json:"files_changed"`
	FilesUnmodified     int    `json:"files_unmodified"`
	DirsNew             int    `json:"dirs_new"`
	DirsChanged         int    `json:"dirs_changed"`
	TotalFilesProcessed int    `json:"total_files_processed"`
	TotalBytesProcessed uint64 `json:"total_bytes_processed"`
	DataAdded           uint64 `json:"data_added"`
}

// Backup runs restic backup with tags, excludes, and JSON summary parsing.
func (r *ResticEngine) Backup(ctx context.Context, opts BackupOpts) (BackupSummary, error) {
	if len(opts.Paths) == 0 {
		return BackupSummary{}, errors.New("backup requires at least one path")
	}

	args := []string{"backup", "--json"}
	for _, tag := range opts.Tags {
		if tag != "" {
			args = append(args, "--tag", tag)
		}
	}
	if opts.ExcludeCaches {
		args = append(args, "--exclude-caches")
	}
	if opts.ExcludeIfPresent != "" {
		args = append(args, "--exclude-if-present", opts.ExcludeIfPresent)
	}
	if opts.DryRun {
		args = append(args, "--dry-run")
	}
	if opts.ReadConcurrency > 0 {
		args = append(args, "--read-concurrency", strconv.Itoa(opts.ReadConcurrency))
	}

	if len(opts.ExcludePatterns) > 0 {
		tmpFile, err := os.CreateTemp("", "lur-excludes-*.txt")
		if err != nil {
			return BackupSummary{}, fmt.Errorf("create exclude temp file: %w", err)
		}
		tmpPath := tmpFile.Name()
		defer os.Remove(tmpPath)

		for _, pat := range opts.ExcludePatterns {
			if _, err := fmt.Fprintln(tmpFile, pat); err != nil {
				_ = tmpFile.Close()
				return BackupSummary{}, fmt.Errorf("write exclude temp file: %w", err)
			}
		}
		if err := tmpFile.Close(); err != nil {
			return BackupSummary{}, fmt.Errorf("close exclude temp file: %w", err)
		}
		args = append(args, "--exclude-file", tmpPath)
	}

	args = append(args, opts.Paths...)

	spec := execx.CmdSpec{
		Name: "restic",
		Args: r.withExtraOpts(args...),
		Env:  r.env,
	}
	var lw *jsonLineWriter
	if opts.OnProgress != nil {
		spec.Env = withProgressFPS(r.env)
		lw = &jsonLineWriter{
			onLine: func(line string) {
				handleResticBackupStatusLine(line, opts.OnProgress)
			},
		}
		spec.Stdout = lw
	}

	res, err := r.runner.Run(ctx, spec)
	if lw != nil {
		lw.Flush()
	}
	if err != nil {
		return BackupSummary{}, fmt.Errorf("restic backup failed: %w", err)
	}

	summary, parseErr := parseResticBackupOutput(res.Stdout)
	summary.DryRun = opts.DryRun
	if parseErr != nil {
		return summary, parseErr
	}
	return summary, nil
}

func parseResticBackupOutput(stdout string) (BackupSummary, error) {
	var summary BackupSummary
	foundSummary := false

	scanner := bufio.NewScanner(strings.NewReader(stdout))
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || !strings.HasPrefix(line, "{") {
			continue
		}
		var ev resticBackupEvent
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			continue
		}
		if ev.MessageType == "summary" {
			foundSummary = true
			summary = BackupSummary{
				SnapshotID:          ev.SnapshotID,
				FilesNew:            ev.FilesNew,
				FilesChanged:        ev.FilesChanged,
				FilesUnmodified:     ev.FilesUnmodified,
				DirsNew:             ev.DirsNew,
				DirsChanged:         ev.DirsChanged,
				TotalFilesProcessed: ev.TotalFilesProcessed,
				TotalBytesProcessed: ev.TotalBytesProcessed,
				DataAdded:           ev.DataAdded,
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return summary, fmt.Errorf("scan restic output: %w", err)
	}
	if !foundSummary {
		return summary, errors.New("restic backup output did not contain a summary event")
	}
	return summary, nil
}

// Snapshots lists all lur-tagged snapshots in the repository.
func (r *ResticEngine) Snapshots(ctx context.Context) ([]Snapshot, error) {
	res, err := r.runner.Run(ctx, execx.CmdSpec{
		Name: "restic",
		Args: r.withExtraOpts("snapshots", "--json", "--tag", "lur"),
		Env:  r.env,
	})
	if err != nil {
		return nil, fmt.Errorf("restic snapshots failed: %w", err)
	}

	raw := strings.TrimSpace(res.Stdout)
	if raw == "" || raw == "null" {
		return nil, nil
	}
	var snaps []Snapshot
	if err := json.Unmarshal([]byte(raw), &snaps); err != nil {
		return nil, fmt.Errorf("parse restic snapshots JSON: %w", err)
	}
	return snaps, nil
}

// DumpFile streams a single file from a snapshot without full restore.
func (r *ResticEngine) DumpFile(ctx context.Context, snapshotID, absPath string) ([]byte, error) {
	if snapshotID == "" || absPath == "" {
		return nil, errors.New("snapshotID and absPath are required for DumpFile")
	}
	var buf bytes.Buffer
	_, err := r.runner.Run(ctx, execx.CmdSpec{
		Name:   "restic",
		Args:   r.withExtraOpts("dump", snapshotID, absPath),
		Env:    r.env,
		Stdout: &buf,
	})
	if err != nil {
		return nil, fmt.Errorf("restic dump %s %s failed: %w", snapshotID, absPath, err)
	}
	return buf.Bytes(), nil
}

type resticLsEntry struct {
	MessageType string `json:"message_type"`
	StructType  string `json:"struct_type"`
	Type        string `json:"type"`
	Path        string `json:"path"`
	Size        uint64 `json:"size"`
}

// ListFiles lists file paths under subPath inside a snapshot.
func (r *ResticEngine) ListFiles(ctx context.Context, snapshotID, subPath string) ([]string, error) {
	entries, err := r.ListFileEntries(ctx, snapshotID, subPath)
	if err != nil {
		return nil, err
	}
	files := make([]string, len(entries))
	for i, e := range entries {
		files[i] = e.Path
	}
	return files, nil
}

// ListFileEntries lists file paths and sizes under subPath inside a snapshot.
func (r *ResticEngine) ListFileEntries(ctx context.Context, snapshotID, subPath string) ([]FileEntry, error) {
	args := []string{"ls", "--json"}
	if subPath != "" {
		args = append(args, "--recursive", snapshotID, subPath)
	} else {
		args = append(args, snapshotID)
	}
	res, err := r.runner.Run(ctx, execx.CmdSpec{
		Name: "restic",
		Args: r.withExtraOpts(args...),
		Env:  r.env,
	})
	if err != nil {
		return nil, fmt.Errorf("restic ls failed: %w", err)
	}

	var entries []FileEntry
	scanner := bufio.NewScanner(strings.NewReader(res.Stdout))
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || !strings.HasPrefix(line, "{") {
			continue
		}
		var entry resticLsEntry
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			continue
		}
		if entry.Type == "file" && entry.Path != "" {
			entries = append(entries, FileEntry{
				Path: entry.Path,
				Size: entry.Size,
			})
		}
	}
	return entries, scanner.Err()
}

// Stats queries repository or single-snapshot size statistics via `restic stats --json`.
func (r *ResticEngine) Stats(ctx context.Context, snapshotID, mode string) (RepoStats, error) {
	if strings.TrimSpace(mode) == "" {
		mode = "raw-data"
	}
	args := []string{"stats", "--json", "--mode", mode}
	if strings.TrimSpace(snapshotID) != "" {
		args = append(args, snapshotID)
	}
	res, err := r.runner.Run(ctx, execx.CmdSpec{
		Name: "restic",
		Args: r.withExtraOpts(args...),
		Env:  r.env,
	})
	if err != nil {
		return RepoStats{}, fmt.Errorf("restic stats failed: %w", err)
	}
	var stats RepoStats
	if err := json.Unmarshal([]byte(strings.TrimSpace(res.Stdout)), &stats); err != nil {
		return RepoStats{}, fmt.Errorf("parse restic stats JSON: %w", err)
	}
	return stats, nil
}

// CryptoInfo verifies repository config format version and active encryption keys.
func (r *ResticEngine) CryptoInfo(ctx context.Context) (RepoCryptoInfo, error) {
	catRes, err := r.runner.Run(ctx, execx.CmdSpec{
		Name: "restic",
		Args: r.withExtraOpts("cat", "config"),
		Env:  r.env,
	})
	if err != nil {
		return RepoCryptoInfo{}, fmt.Errorf("restic cat config failed: %w", err)
	}

	var info RepoCryptoInfo
	if err := json.Unmarshal([]byte(strings.TrimSpace(catRes.Stdout)), &info); err != nil {
		return RepoCryptoInfo{}, fmt.Errorf("parse restic config JSON: %w", err)
	}
	info.Cipher = "AES-256-CTR + Poly1305-AES"
	info.KDF = "scrypt"

	keyRes, err := r.runner.Run(ctx, execx.CmdSpec{
		Name: "restic",
		Args: r.withExtraOpts("key", "list", "--json"),
		Env:  r.env,
	})
	if err != nil {
		return info, fmt.Errorf("restic key list failed: %w", err)
	}
	var keys []json.RawMessage
	if err := json.Unmarshal([]byte(strings.TrimSpace(keyRes.Stdout)), &keys); err != nil {
		return info, fmt.Errorf("parse restic key list JSON: %w", err)
	}
	info.KeyCount = len(keys)
	info.EncryptionValid = info.Version >= 2 && info.KeyCount >= 1
	return info, nil
}

// Restore extracts snapshot contents to opts.TargetDir.
func (r *ResticEngine) Restore(ctx context.Context, opts RestoreOpts) error {
	if opts.SnapshotID == "" || opts.TargetDir == "" {
		return errors.New("SnapshotID and TargetDir are required for Restore")
	}
	args := []string{"restore", opts.SnapshotID, "--target", opts.TargetDir}
	if opts.OnProgress != nil {
		args = append(args, "--json")
	}
	for _, inc := range opts.Includes {
		if inc != "" {
			args = append(args, "--include", inc)
		}
	}
	if opts.DryRun {
		args = append(args, "--dry-run")
	}
	spec := execx.CmdSpec{
		Name: "restic",
		Args: r.withExtraOpts(args...),
		Env:  r.env,
	}
	var lw *jsonLineWriter
	if opts.OnProgress != nil {
		spec.Env = withProgressFPS(r.env)
		lw = &jsonLineWriter{
			onLine: func(line string) {
				handleResticRestoreStatusLine(line, opts.OnProgress)
			},
		}
		spec.Stdout = lw
	}
	_, err := r.runner.Run(ctx, spec)
	if lw != nil {
		lw.Flush()
	}
	if err != nil {
		return fmt.Errorf("restic restore failed: %w", err)
	}
	return nil
}

type resticForgetGroup struct {
	Remove []json.RawMessage `json:"remove"`
}

// Forget applies the configured retention policy to lur-tagged snapshots.
func (r *ResticEngine) Forget(ctx context.Context, policy RetentionPolicy) (ForgetResult, error) {
	args := []string{"forget", "--json", "--tag", "lur"}
	if policy.KeepDaily > 0 {
		args = append(args, "--keep-daily", strconv.Itoa(policy.KeepDaily))
	}
	if policy.KeepWeekly > 0 {
		args = append(args, "--keep-weekly", strconv.Itoa(policy.KeepWeekly))
	}
	if policy.KeepMonthly > 0 {
		args = append(args, "--keep-monthly", strconv.Itoa(policy.KeepMonthly))
	}
	if policy.Prune {
		args = append(args, "--prune")
	}
	if policy.DryRun {
		args = append(args, "--dry-run")
	}

	res, err := r.runner.Run(ctx, execx.CmdSpec{
		Name: "restic",
		Args: r.withExtraOpts(args...),
		Env:  r.env,
	})
	if err != nil {
		return ForgetResult{}, fmt.Errorf("restic forget failed: %w", err)
	}

	result := ForgetResult{RawOutput: res.Stdout}
	var groups []resticForgetGroup
	if err := json.Unmarshal([]byte(strings.TrimSpace(res.Stdout)), &groups); err == nil {
		for _, g := range groups {
			result.RemovedSnapshots += len(g.Remove)
		}
	}
	return result, nil
}
