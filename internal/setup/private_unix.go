//go:build unix

package setup

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// checkPrivateDir refuses a directory (or its parent) that is a symlink, is
// owned by another user, or is writable by other users: anyone who can write
// there could swap the credentials file or the installed binary.
func checkPrivateDir(dir string) error {
	for _, d := range []string{dir, filepath.Dir(dir)} {
		st, err := os.Lstat(d)
		if err != nil {
			return err
		}
		if st.Mode()&os.ModeSymlink != 0 && d == dir {
			return fmt.Errorf("%s is a symlink; refusing to store credentials or binaries through it", d)
		}
		if st.Mode()&os.ModeSymlink != 0 {
			continue // a symlinked parent (e.g. a dotfiles-managed ~/.config) is the user's own choice
		}
		sys, ok := st.Sys().(*syscall.Stat_t)
		if ok && int(sys.Uid) != os.Getuid() && sys.Uid != 0 {
			return fmt.Errorf("%s is owned by another user; choose a folder you own", d)
		}
		// World-writable is never acceptable (unless sticky, like /tmp). Group
		// write is tolerated only for the user's own primary group: with the
		// common "user private group" setup (umask 002) that group is just them.
		perm, sticky := st.Mode().Perm(), st.Mode()&os.ModeSticky != 0
		ownGroup := ok && int(sys.Gid) == os.Getgid()
		if !sticky && (perm&0o002 != 0 || (perm&0o020 != 0 && !ownGroup)) {
			return fmt.Errorf("%s is writable by other users (mode %v); run chmod go-w on it or choose another folder", d, perm)
		}
	}
	return nil
}
