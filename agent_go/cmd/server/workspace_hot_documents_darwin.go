//go:build darwin

package server

import (
	"os"
	"syscall"
)

func hotChangeTime(info os.FileInfo) ([2]int64, bool) {
	if info == nil {
		return [2]int64{}, false
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || st == nil {
		return [2]int64{}, false
	}
	return [2]int64{int64(st.Ctimespec.Sec), int64(st.Ctimespec.Nsec)}, true
}
