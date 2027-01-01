//go:build !windows

package neoread

import "os"

func activateMigrationEntry(from, to string) error { return os.Rename(from, to) }

func finishMigrationRemoval(_ string, err error) error { return err }
