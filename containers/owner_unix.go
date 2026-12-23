//go:build !windows

package containers

import (
	"os"
	"syscall"
)

func retainOwner(f *os.File, s os.FileInfo) error {
	if owner, ok := s.Sys().(*syscall.Stat_t); ok {
		return f.Chown(int(owner.Uid), int(owner.Gid))
	}
	return nil
}
