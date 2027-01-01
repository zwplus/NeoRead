package neoread

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/windows"
)

// SQLite or another reader may briefly hold a verified staging directory
// without delete sharing. Move without REPLACE_EXISTING even on retries.
// The caller still verifies the installed contents before completing.
func activateMigrationEntry(from, to string) error {
	src, err := windows.UTF16PtrFromString(from)
	if err != nil {
		return err
	}
	dst, err := windows.UTF16PtrFromString(to)
	if err != nil {
		return err
	}
	original, err := os.Lstat(from)
	if err != nil {
		return err
	}
	for delay := 5 * time.Millisecond; ; delay *= 2 {
		err = windows.MoveFileEx(src, dst, 0)
		if err == nil {
			return nil
		}
		if !original.IsDir() || delay > 160*time.Millisecond || (!errors.Is(err, windows.ERROR_ACCESS_DENIED) && !errors.Is(err, windows.ERROR_SHARING_VIOLATION)) {
			break
		}
		time.Sleep(delay)
		if pathExists(to) {
			return migrationErrorf("target_conflict", "迁移目标已存在，未覆盖：%s", to)
		}
		current, checkErr := os.Lstat(from)
		if checkErr != nil {
			return checkErr
		}
		if !current.IsDir() || !os.SameFile(original, current) {
			return migrationErrorf("source_location_changed", "待迁移目录已变化，未继续迁移")
		}
	}
	return &os.LinkError{Op: "rename", Old: from, New: to, Err: err}
}

// RemoveAll may have unlinked every file before Windows releases the last
// directory entry. Retry only the empty directory chain it reported, never
// a recursive delete: newly arrived files must survive and cause an error.
func finishMigrationRemoval(root string, failure error) error {
	var pathErr *os.PathError
	if !errors.Is(failure, windows.ERROR_DIR_NOT_EMPTY) || !errors.As(failure, &pathErr) {
		return failure
	}
	rel, err := filepath.Rel(root, pathErr.Path)
	if err != nil || !filepath.IsLocal(rel) {
		return failure
	}
	for delay := 5 * time.Millisecond; delay <= 160*time.Millisecond; delay *= 2 {
		time.Sleep(delay)
		// Check every ancestor from the quarantine root down before trying
		// RemoveDirectory. Neither files nor junctions are valid here.
		path := root
		for _, part := range append([]string{"."}, strings.Split(rel, string(os.PathSeparator))...) {
			path = filepath.Join(path, part)
			info, err := os.Lstat(path)
			if err != nil || !info.IsDir() {
				return failure
			}
		}
		for {
			ptr, err := windows.UTF16PtrFromString(path)
			if err != nil {
				return failure
			}
			if err = windows.RemoveDirectory(ptr); err != nil {
				if !errors.Is(err, windows.ERROR_DIR_NOT_EMPTY) {
					return failure
				}
				break
			}
			if rel == "." {
				return nil
			}
			rel = filepath.Dir(rel)
			path = filepath.Dir(path)
		}
	}
	return failure
}
