//go:build unix

package server

import "syscall"

func machineDiskUsage(path string) (used, free, total uint64, ok bool) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil || st.Blocks == 0 {
		return 0, 0, 0, false
	}
	bsize := uint64(st.Bsize)
	total = st.Blocks * bsize
	free = st.Bavail * bsize
	if total >= free {
		used = total - free
	}
	return used, free, total, true
}
