//go:build linux

package api

import (
	"os"

	"golang.org/x/sys/unix"
)

// statTimes reads all four timestamps with statx (no symlink following, so a
// link reports its own times, matching the Lstat the caller did).
func statTimes(path string, fi os.FileInfo) fileTimes {
	var st unix.Statx_t
	mask := unix.STATX_BASIC_STATS | unix.STATX_BTIME
	if err := unix.Statx(unix.AT_FDCWD, path, unix.AT_SYMLINK_NOFOLLOW, mask, &st); err != nil {
		m := float64(fi.ModTime().UnixNano()) / 1e9
		return fileTimes{Modify: &m}
	}
	ts := func(t unix.StatxTimestamp) *float64 { return fptr(float64(t.Sec) + float64(t.Nsec)/1e9) }
	ft := fileTimes{
		Access: ts(st.Atime),
		Modify: ts(st.Mtime),
		Change: ts(st.Ctime),
		Inode:  st.Ino,
		Nlink:  uint64(st.Nlink),
		UID:    &st.Uid,
		GID:    &st.Gid,
	}
	if st.Mask&unix.STATX_BTIME != 0 && st.Btime.Sec != 0 {
		ft.Birth = ts(st.Btime)
	}
	return ft
}
