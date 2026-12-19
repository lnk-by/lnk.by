//go:build unix

package db

import (
	"os"
	"path/filepath"
	"syscall"
)

// lockDownload takes an exclusive lock that test processes on this machine share while the Postgres
// binary is downloaded (see startPostgres), and returns its release. Without a lock file it does not lock.
func lockDownload() func() {
	dir := cacheDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return func() {}
	}
	f, err := os.OpenFile(filepath.Join(dir, ".download-"+pgVersion+".lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return func() {}
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		_ = f.Close()
		return func() {}
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}
}
