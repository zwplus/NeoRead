// Package testutil provides filesystem fixtures for integration tests.
package testutil

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
)

// NeedsJunction detects ERROR_PRIVILEGE_NOT_HELD for unprivileged Windows symlinks.
func NeedsJunction(err error) bool {
	return runtime.GOOS == "windows" && errors.Is(err, syscall.Errno(1314))
}

// Link makes a real symlink when supported. On unprivileged Windows a
// junction still exercises Lstat, reparse-point and path traversal checks.
// For leaf checks link to the directory containing the protected file.
func Link(target, path string) error {
	err := os.Symlink(target, path)
	if !NeedsJunction(err) {
		return err
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(filepath.Dir(path), target)
	}
	info, err := os.Stat(target)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		target = filepath.Dir(target)
	}
	output, err := exec.Command("node", "-e", `require("node:fs").symlinkSync(process.argv[1],process.argv[2],"junction")`, target, path).CombinedOutput()
	if err != nil {
		return fmt.Errorf("junction: %w: %s", err, output)
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	dest, err := os.Stat(resolved)
	if err != nil {
		return err
	}
	expected, err := os.Stat(target)
	if err != nil {
		return err
	}
	if !os.SameFile(expected, dest) {
		return fmt.Errorf("junction target mismatch: %s", path)
	}
	return nil
}
