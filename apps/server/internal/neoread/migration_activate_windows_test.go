package neoread

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestWindowsMigrationActivation(t *testing.T) {
	dir := testLibraryDir(t)
	from, to := filepath.Join(dir, "staged"), filepath.Join(dir, "installed")
	if err := os.Mkdir(from, 0700); err != nil {
		t.Fatal(err)
	}
	ptr, err := windows.UTF16PtrFromString(from)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(ptr, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(from, to); err == nil {
		windows.CloseHandle(h)
		t.Fatal("fixture failed to lock directory")
	}
	released := make(chan error, 1)
	go func() { time.Sleep(30 * time.Millisecond); released <- windows.CloseHandle(h) }()
	err = activateMigrationEntry(from, to)
	if closeErr := <-released; closeErr != nil {
		t.Fatal(closeErr)
	}
	if err != nil || pathExists(from) || !pathExists(to) {
		t.Fatal("activation after release", err)
	}
	old, newPath := filepath.Join(dir, "file"), filepath.Join(dir, "existing")
	if err := os.WriteFile(old, []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(newPath, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := activateMigrationEntry(old, newPath); err == nil {
		t.Fatal("existing file overwritten")
	}
	if b, err := os.ReadFile(newPath); err != nil || string(b) != "keep" {
		t.Fatal("existing data lost", err)
	}
}

func TestMigrationCopyRechecksTransientFile(t *testing.T) {
	source := testLibraryDir(t)
	dest := filepath.Join(testLibraryDir(t), "copy")
	stable := filepath.Join(source, "a.txt")
	temporary := filepath.Join(source, "NEOREAD.SQLITE-SHM.tmp")
	if err := os.WriteFile(stable, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(temporary, []byte("transient"), 0600); err != nil {
		t.Fatal(err)
	}
	seen := 0
	err := copyMigrationTree(source, dest, func(name string) bool {
		if name == filepath.Base(temporary) {
			seen++
			if err := os.Remove(temporary); err != nil {
				t.Fatal(err)
			}
		}
		return false
	})
	if err != nil || seen != 1 {
		t.Fatal(seen, err)
	}
	want, _, err := treeDigest(source)
	if err != nil {
		t.Fatal(err)
	}
	if got, _, err := treeDigest(dest); err != nil || got != want {
		t.Fatal("copy mismatch", err)
	}
	if err := copyMigrationTree(source, dest, migrationExcluded); err == nil {
		t.Fatal("accepted existing destination")
	}
	if b, err := os.ReadFile(filepath.Join(dest, "a.txt")); err != nil || string(b) != "keep" {
		t.Fatal("existing destination changed", err)
	}
}

func TestWindowsMigrationRemovalOnlyRetriesEmptyDirectories(t *testing.T) {
	parent := testLibraryDir(t)
	root := filepath.Join(parent, "quarantine")
	child := filepath.Join(root, "nested", "library")
	if err := os.MkdirAll(child, 0700); err != nil {
		t.Fatal(err)
	}
	failure := &os.PathError{Op: "unlinkat", Path: child, Err: windows.ERROR_DIR_NOT_EMPTY}
	newFile := filepath.Join(child, "arrived")
	if err := os.WriteFile(newFile, []byte("preserve"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := finishMigrationRemoval(root, failure); err == nil {
		t.Fatal("unexpected success with a new file")
	}
	if b, err := os.ReadFile(newFile); err != nil || string(b) != "preserve" {
		t.Fatal("lost new file", err)
	}
	if err := os.Remove(newFile); err != nil {
		t.Fatal(err)
	}
	if err := finishMigrationRemoval(root, failure); err != nil || pathExists(root) {
		t.Fatal("empty chain remained", err)
	}
	outside := filepath.Join(parent, "unrelated")
	if err := os.Mkdir(outside, 0700); err != nil {
		t.Fatal(err)
	}
	failure.Path = outside
	if err := finishMigrationRemoval(root, failure); err == nil || !pathExists(outside) {
		t.Fatal("escaped quarantine")
	}
}
