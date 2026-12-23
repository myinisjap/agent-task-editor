//go:build !windows

package storage

import (
	"os"
	"syscall"
)

// chownLike gives dst the same owner as the file described by st. Best effort:
// only root can chown to another user, and failure is harmless for non-root.
func chownLike(dst string, st os.FileInfo) error {
	if s, ok := st.Sys().(*syscall.Stat_t); ok {
		_ = os.Chown(dst, int(s.Uid), int(s.Gid))
	}
	return nil
}
