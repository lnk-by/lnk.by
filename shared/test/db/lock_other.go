//go:build !unix

package db

// lockDownload does not lock where there is no flock; downloads are still retried (see startPostgres).
func lockDownload() func() { return func() {} }
