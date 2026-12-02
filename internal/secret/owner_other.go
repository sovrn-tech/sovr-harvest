//go:build !unix

package secret

import "io/fs"

// checkOwner is a no-op on systems that have no Unix file owner.
func checkOwner(fs.FileInfo, string) error { return nil }
