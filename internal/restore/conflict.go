package restore

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/lnxgrm/lur/internal/config"
	"github.com/lnxgrm/lur/internal/manifest"
)

// ApplyStats summarizes file restore actions.
type ApplyStats struct {
	RestoredFiles  int
	BackedUpFiles  int
	SkippedFiles   int
	BackupDir      string
}

// ApplyStagedHome moves/copies files from stagingRoot/<trimmed sourceHome> into targetHome
// applying home-path mapping and conflict resolution.
func ApplyStagedHome(stagingRoot, sourceHome, targetHome, strategy string, now time.Time) (ApplyStats, error) {
	return ApplyStagedHomeWithProgress(stagingRoot, sourceHome, targetHome, strategy, now, nil)
}

// ApplyStagedHomeWithProgress applies staged files to targetHome while reporting per-file progress.
func ApplyStagedHomeWithProgress(
	stagingRoot, sourceHome, targetHome, strategy string,
	now time.Time,
	onProgress func(done, total int, currentPath string),
) (ApplyStats, error) {
	var stats ApplyStats
	srcRoot := filepath.Join(stagingRoot, strings.TrimPrefix(filepath.Clean(sourceHome), "/"))
	if _, err := os.Stat(srcRoot); err != nil {
		return stats, fmt.Errorf("staged source home %s not found: %w", srcRoot, err)
	}

	backupRoot := filepath.Join(targetHome, ".lur-backup")
	backupBase := filepath.Join(backupRoot, now.Format("20060102-150405"))
	manifestPrefix := filepath.ToSlash(manifest.StagingSubdir)

	totalItems := 0
	if onProgress != nil {
		totalItems = countStagedItems(srcRoot, manifestPrefix)
	}
	processedItems := 0
	reportItem := func(relSlash string) {
		if onProgress != nil {
			processedItems++
			onProgress(processedItems, totalItems, relSlash)
		}
	}

	createdDirs := make(map[string]struct{})
	ensureDir := func(dir string, perm fs.FileMode) error {
		if _, ok := createdDirs[dir]; ok {
			return nil
		}
		if err := os.MkdirAll(dir, perm); err != nil {
			return err
		}
		createdDirs[dir] = struct{}{}
		return nil
	}
	ensurePrivateDir := func(dir string) error {
		if _, ok := createdDirs[dir]; ok {
			return nil
		}
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
		_ = os.Chmod(dir, 0o700)
		createdDirs[dir] = struct{}{}
		return nil
	}

	err := filepath.WalkDir(srcRoot, func(srcPath string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if srcPath == srcRoot {
			return nil
		}
		rel, err := filepath.Rel(srcRoot, srcPath)
		if err != nil {
			return err
		}
		relSlash := filepath.ToSlash(rel)
		if relSlash == ".lur-backup" || strings.HasPrefix(relSlash, ".lur-backup/") {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if relSlash == manifestPrefix || strings.HasPrefix(relSlash, manifestPrefix+"/") {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}

		dstPath := filepath.Join(targetHome, rel)
		typ := d.Type()

		if typ&os.ModeSymlink != 0 {
			linkTarget, err := os.Readlink(srcPath)
			if err != nil {
				return err
			}
			// Remap symlinks that pointed inside sourceHome to targetHome.
			if strings.HasPrefix(linkTarget, sourceHome+"/") {
				linkTarget = filepath.Join(targetHome, strings.TrimPrefix(linkTarget, sourceHome+"/"))
			}
			handled, err := handleExistingConflict(dstPath, rel, backupRoot, backupBase, strategy, &stats, ensurePrivateDir)
			if err != nil {
				return err
			}
			if handled == conflictActionSkip {
				reportItem(relSlash)
				return nil
			}
			if err := ensureDir(filepath.Dir(dstPath), 0o755); err != nil {
				return err
			}
			if err := os.Symlink(linkTarget, dstPath); err != nil {
				return err
			}
			stats.RestoredFiles++
			reportItem(relSlash)
			return nil
		}

		info, err := d.Info()
		if err != nil {
			return err
		}
		if typ.IsDir() {
			return ensureDir(dstPath, info.Mode().Perm())
		}

		handled, err := handleExistingConflict(dstPath, rel, backupRoot, backupBase, strategy, &stats, ensurePrivateDir)
		if err != nil {
			return err
		}
		if handled == conflictActionSkip {
			reportItem(relSlash)
			return nil
		}
		if err := ensureDir(filepath.Dir(dstPath), 0o755); err != nil {
			return err
		}
		if err := moveOrCopyFile(srcPath, dstPath, info.Mode().Perm()); err != nil {
			return err
		}
		stats.RestoredFiles++
		reportItem(relSlash)
		return nil
	})

	return stats, err
}

func countStagedItems(srcRoot, manifestPrefix string) int {
	total := 0
	_ = filepath.WalkDir(srcRoot, func(srcPath string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || srcPath == srcRoot {
			return nil
		}
		rel, err := filepath.Rel(srcRoot, srcPath)
		if err != nil {
			return nil
		}
		relSlash := filepath.ToSlash(rel)
		if relSlash == ".lur-backup" || strings.HasPrefix(relSlash, ".lur-backup/") ||
			relSlash == manifestPrefix || strings.HasPrefix(relSlash, manifestPrefix+"/") {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 || !d.IsDir() {
			total++
		}
		return nil
	})
	return total
}

type conflictAction int

const (
	conflictActionProceed conflictAction = iota
	conflictActionSkip
)

func handleExistingConflict(
	dstPath, rel, backupRoot, backupBase, strategy string,
	stats *ApplyStats,
	ensurePrivateDir func(string) error,
) (conflictAction, error) {
	_, err := os.Lstat(dstPath)
	if os.IsNotExist(err) {
		return conflictActionProceed, nil
	}
	if err != nil {
		return conflictActionProceed, err
	}

	switch strategy {
	case config.ConflictSkip:
		stats.SkippedFiles++
		return conflictActionSkip, nil
	case config.ConflictOverwrite:
		if err := os.RemoveAll(dstPath); err != nil {
			return conflictActionProceed, fmt.Errorf("remove existing %s: %w", dstPath, err)
		}
		return conflictActionProceed, nil
	case config.ConflictBackup, "":
		if err := ensurePrivateDir(backupRoot); err != nil {
			return conflictActionProceed, fmt.Errorf("create backup root %s: %w", backupRoot, err)
		}
		if err := ensurePrivateDir(backupBase); err != nil {
			return conflictActionProceed, fmt.Errorf("create backup dir %s: %w", backupBase, err)
		}
		bakPath := filepath.Join(backupBase, rel)
		if err := os.MkdirAll(filepath.Dir(bakPath), 0o700); err != nil {
			return conflictActionProceed, fmt.Errorf("create backup dir for %s: %w", bakPath, err)
		}
		if err := moveOrCopyPath(dstPath, bakPath); err != nil {
			return conflictActionProceed, fmt.Errorf("backup conflict %s -> %s: %w", dstPath, bakPath, err)
		}
		stats.BackedUpFiles++
		stats.BackupDir = backupBase
		return conflictActionProceed, nil
	default:
		return conflictActionProceed, fmt.Errorf("unknown conflict strategy %q", strategy)
	}
}

func moveOrCopyPath(src, dst string) error {
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	info, err := os.Lstat(src)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		target, err := os.Readlink(src)
		if err != nil {
			return err
		}
		if err := os.Symlink(target, dst); err != nil {
			return err
		}
		return os.Remove(src)
	}
	if info.IsDir() {
		if err := copyDirRecursive(src, dst); err != nil {
			return err
		}
		return os.RemoveAll(src)
	}
	return moveOrCopyFile(src, dst, info.Mode().Perm())
}

func moveOrCopyFile(src, dst string, mode fs.FileMode) error {
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return os.Remove(src)
}

func copyDirRecursive(srcDir, dstDir string) error {
	return filepath.WalkDir(srcDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(srcDir, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dstDir, rel)
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		if d.IsDir() {
			return os.MkdirAll(target, info.Mode().Perm())
		}
		if info.Mode()&os.ModeSymlink != 0 {
			link, err := os.Readlink(path)
			if err != nil {
				return err
			}
			return os.Symlink(link, target)
		}
		in, err := os.Open(path)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, info.Mode().Perm())
		if err != nil {
			return err
		}
		if _, err := io.Copy(out, in); err != nil {
			_ = out.Close()
			return err
		}
		return out.Close()
	})
}
