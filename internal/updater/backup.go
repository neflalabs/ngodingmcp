package updater

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

var (
	// ErrInvalidBackupName indicates a backup filename failed strict basename or suffix validation.
	ErrInvalidBackupName = errors.New("invalid backup filename")
	// ErrBackupNotFound indicates the requested backup file does not exist.
	ErrBackupNotFound = errors.New("backup file not found")
)

// BackupEntry describes one retained .nfla.prev binary snapshot.
type BackupEntry struct {
	Name           string    `json:"name"`
	Version        string    `json:"version"`
	SizeBytes      int64     `json:"sizeBytes"`
	CreatedAt      time.Time `json:"createdAt"`
	IsCurrentMatch bool      `json:"isCurrentMatch"`
}

// RollbackResult reports the outcome of restoring a .nfla.prev snapshot.
type RollbackResult struct {
	RestoredFrom string `json:"restoredFrom"`
	RestoredVer  string `json:"restoredVersion"`
	SavedActive  string `json:"savedActiveBackup,omitempty"`
	Restarted    bool   `json:"restarting"`
	Message      string `json:"message"`
}

// PruneResult reports how many old snapshots were removed.
type PruneResult struct {
	Removed    []string `json:"removed"`
	FreedBytes int64    `json:"freedBytes"`
	Remaining  int      `json:"remaining"`
}

func isValidBackupName(targetExe, name string) bool {
	if name == "" || strings.Contains(name, "/") || strings.Contains(name, `\`) || strings.Contains(name, "..") {
		return false
	}
	if filepath.Base(name) != name {
		return false
	}
	prefix := filepath.Base(targetExe) + "."
	return strings.HasPrefix(name, prefix) && strings.HasSuffix(name, BackupSuffix) && len(name) > len(prefix)+len(BackupSuffix)
}

func validateBackupPath(targetExe, name string) (string, os.FileInfo, error) {
	if !isValidBackupName(targetExe, name) {
		return "", nil, fmt.Errorf("%w: %q", ErrInvalidBackupName, name)
	}
	full := filepath.Join(filepath.Dir(targetExe), name)
	fi, err := os.Lstat(full)
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil, fmt.Errorf("%w: %q", ErrBackupNotFound, name)
		}
		return "", nil, err
	}
	if !fi.Mode().IsRegular() {
		return "", nil, fmt.Errorf("%w: %q is not a regular file", ErrInvalidBackupName, name)
	}
	return full, fi, nil
}

func parseBackupMeta(targetExe, name string, fallbackModTime time.Time) (string, time.Time) {
	prefix := filepath.Base(targetExe) + "."
	mid := strings.TrimSuffix(strings.TrimPrefix(name, prefix), BackupSuffix)
	if idx := strings.LastIndex(mid, "."); idx > 0 {
		verPart := mid[:idx]
		tsPart := mid[idx+1:]
		if dash := strings.Index(tsPart, "-"); dash > 0 {
			tsPart = tsPart[:dash]
		}
		if sec, err := strconv.ParseInt(tsPart, 10, 64); err == nil && sec > 0 {
			return verPart, time.Unix(sec, 0).UTC()
		}
	}
	if mid == "" {
		mid = "unknown"
	}
	return mid, fallbackModTime.UTC()
}

func sha256File(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func findMatchingBackup(targetExe, candidatePath string) (string, bool) {
	candInfo, err := os.Lstat(candidatePath)
	if err != nil || !candInfo.Mode().IsRegular() {
		return "", false
	}
	candSum, err := sha256File(candidatePath)
	if err != nil {
		return "", false
	}
	dir := filepath.Dir(targetExe)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", false
	}
	for _, de := range entries {
		name := de.Name()
		if !isValidBackupName(targetExe, name) {
			continue
		}
		full := filepath.Join(dir, name)
		fi, err := os.Lstat(full)
		if err != nil || !fi.Mode().IsRegular() || fi.Size() != candInfo.Size() {
			continue
		}
		if sum, err := sha256File(full); err == nil && sum == candSum {
			return full, true
		}
	}
	return "", false
}

// ListBackups returns all regular .nfla.prev snapshots next to targetExe sorted newest first.
func ListBackups(targetExe string) ([]BackupEntry, error) {
	return listBackups(targetExe, true)
}

func listBackups(targetExe string, includeMatch bool) ([]BackupEntry, error) {
	dir := filepath.Dir(targetExe)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("read backup directory: %w", err)
	}
	var curSize int64 = -1
	var curHash string
	if includeMatch {
		if cfi, err := os.Lstat(targetExe); err == nil && cfi.Mode().IsRegular() {
			curSize = cfi.Size()
			if sum, err := sha256File(targetExe); err == nil {
				curHash = sum
			}
		}
	}

	out := make([]BackupEntry, 0)
	for _, de := range entries {
		name := de.Name()
		if !isValidBackupName(targetExe, name) {
			continue
		}
		full := filepath.Join(dir, name)
		fi, err := os.Lstat(full)
		if err != nil || !fi.Mode().IsRegular() {
			continue
		}
		ver, created := parseBackupMeta(targetExe, name, fi.ModTime())
		matched := false
		if includeMatch && curHash != "" && fi.Size() == curSize {
			if sum, err := sha256File(full); err == nil && sum == curHash {
				matched = true
			}
		}
		out = append(out, BackupEntry{
			Name:           name,
			Version:        ver,
			SizeBytes:      fi.Size(),
			CreatedAt:      created,
			IsCurrentMatch: matched,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.After(out[j].CreatedAt)
		}
		return out[i].Name > out[j].Name
	})
	return out, nil
}

// DeleteBackup removes a single validated .nfla.prev snapshot next to targetExe.
func DeleteBackup(targetExe, name string) error {
	full, _, err := validateBackupPath(targetExe, name)
	if err != nil {
		return err
	}
	if err := os.Remove(full); err != nil {
		return fmt.Errorf("delete backup %q: %w", name, err)
	}
	syncDir(filepath.Dir(targetExe))
	return nil
}

// PruneBackups deletes the oldest .nfla.prev snapshots beyond keepLast.
func PruneBackups(targetExe string, keepLast int) (PruneResult, error) {
	if keepLast < 0 {
		return PruneResult{}, errors.New("keepLast must be >= 0")
	}
	list, err := listBackups(targetExe, false)
	if err != nil {
		return PruneResult{}, err
	}
	res := PruneResult{
		Removed:   make([]string, 0),
		Remaining: len(list),
	}
	if len(list) <= keepLast {
		return res, nil
	}
	dir := filepath.Dir(targetExe)
	for _, entry := range list[keepLast:] {
		full := filepath.Join(dir, entry.Name)
		if fi, err := os.Lstat(full); err != nil || !fi.Mode().IsRegular() {
			continue
		}
		if err := os.Remove(full); err != nil {
			return res, fmt.Errorf("prune backup %q: %w", entry.Name, err)
		}
		res.Removed = append(res.Removed, entry.Name)
		res.FreedBytes += entry.SizeBytes
		res.Remaining--
	}
	if len(res.Removed) > 0 {
		syncDir(dir)
	}
	return res, nil
}

func copyFileToTemp(srcPath, dir string) (string, error) {
	in, err := os.Open(srcPath)
	if err != nil {
		return "", fmt.Errorf("open backup: %w", err)
	}
	defer in.Close()
	tmp, err := os.CreateTemp(dir, ".ngodingmcp-rollback-*")
	if err != nil {
		return "", fmt.Errorf("create staging file: %w", err)
	}
	tmpPath := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			_ = tmp.Close()
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := io.Copy(tmp, in); err != nil {
		return "", fmt.Errorf("copy backup to staging: %w", err)
	}
	if err := tmp.Chmod(0o755); err != nil {
		return "", fmt.Errorf("chmod staging file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		return "", fmt.Errorf("sync staging file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return "", fmt.Errorf("close staging file: %w", err)
	}
	ok = true
	return tmpPath, nil
}

// rollbackExecutable restores backup name onto targetExe while keeping the backup
// intact and saving the currently active binary as a .nfla.prev snapshot so the
// user can roll forward or backward repeatedly.
func rollbackExecutable(ctx context.Context, targetExe, name, activeVersion string, preflight func(context.Context, string) (string, error)) (RollbackResult, error) {
	backupPath, _, err := validateBackupPath(targetExe, name)
	if err != nil {
		return RollbackResult{}, err
	}
	if preflight == nil {
		preflight = PreflightExecutable
	}
	reportedVer, err := preflight(ctx, backupPath)
	if err != nil {
		return RollbackResult{}, err
	}
	tmpPath, err := copyFileToTemp(backupPath, filepath.Dir(targetExe))
	if err != nil {
		return RollbackResult{}, err
	}
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()
	savedPath, err := AtomicReplaceWithVersion(targetExe, tmpPath, activeVersion)
	if err != nil {
		return RollbackResult{}, err
	}
	cleanupTmp = false
	savedName := ""
	if savedPath != "" {
		savedName = filepath.Base(savedPath)
	}
	return RollbackResult{
		RestoredFrom: name,
		RestoredVer:  reportedVer,
		SavedActive:  savedName,
	}, nil
}
