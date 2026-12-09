//go:build windows

package server

func machineDiskUsage(string) (used, free, total uint64, ok bool) {
	return 0, 0, 0, false
}
