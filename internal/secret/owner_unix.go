//go:build unix

package secret

import (
	"fmt"
	"io/fs"
	"os"
	"syscall"
)

// checkOwner makes sure that the current user or root owns the secrets file.
// A file with mode 0600 is readable only by its owner. Thus, an unexpected
// owner can read the mnemonics.
func checkOwner(fi fs.FileInfo, path string) error {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return nil
	}
	return checkUID(int(st.Uid), os.Getuid(), path)
}

// checkUID accepts a file owner that is the current user or root. This
// check also applies when the current user is root.
func checkUID(owner, current int, path string) error {
	if owner != 0 && owner != current {
		return fmt.Errorf("secrets file %s is owned by uid %d, not uid %d", path, owner, current)
	}
	return nil
}
