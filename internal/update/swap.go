package update

import (
	"fmt"
	"os"
)

// Swap replaces the executable at exe with the verified file at newFile,
// keeping the old one as exe+".old" for rollback. Linux and Windows both
// allow renaming a running executable, so this works while it runs; the new
// version takes effect on the next start.
func Swap(exe, newFile string) error {
	old := exe + ".old"
	_ = os.Remove(old)
	if err := os.Rename(exe, old); err != nil {
		return fmt.Errorf("move current binary aside: %w", err)
	}
	if err := os.Rename(newFile, exe); err != nil {
		_ = os.Rename(old, exe) // put it back
		return fmt.Errorf("install new binary: %w", err)
	}
	return os.Chmod(exe, 0o755)
}

// Rollback puts exe+".old" back in place.
func Rollback(exe string) error {
	old := exe + ".old"
	if _, err := os.Stat(old); err != nil {
		return fmt.Errorf("no previous version to roll back to")
	}
	bad := exe + ".bad"
	_ = os.Remove(bad)
	if err := os.Rename(exe, bad); err != nil {
		return err
	}
	if err := os.Rename(old, exe); err != nil {
		_ = os.Rename(bad, exe)
		return err
	}
	return nil
}
