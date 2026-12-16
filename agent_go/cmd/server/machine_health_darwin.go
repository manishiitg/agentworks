//go:build darwin

package server

import (
	"bufio"
	"context"
	"os/exec"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// fillDarwinMachineHealth reads a Mac's CPU, memory and uptime, which /proc gives on Linux (#8617).
// CPU is the sum of every process's ps share over all cores, from the snapshot the caller already took.
func fillDarwinMachineHealth(h *sshMachineHealth, procs []machineProcess) {
	if len(procs) > 0 {
		h.CPUPercent = clampPercent(int(machineCPUTotal(procs, runtime.NumCPU()) + 0.5))
	}
	if total, err := unix.SysctlUint64("hw.memsize"); err == nil {
		h.MemTotalBytes = total
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if out, err := exec.CommandContext(ctx, "vm_stat").Output(); err == nil {
			if used, ok := parseVMStatUsed(string(out)); ok && used <= total {
				h.MemUsedBytes = used
			}
		}
	}
	if boot, err := unix.SysctlTimeval("kern.boottime"); err == nil && boot.Sec > 0 {
		h.UptimeSeconds = time.Now().Unix() - boot.Sec
	}
}

var vmStatPageSize = regexp.MustCompile(`page size of (\d+) bytes`)

// parseVMStatUsed matches Activity Monitor's "Memory Used": active + wired + compressed pages.
func parseVMStatUsed(raw string) (uint64, bool) {
	page := uint64(4096)
	if m := vmStatPageSize.FindStringSubmatch(raw); len(m) == 2 {
		if v, err := strconv.ParseUint(m[1], 10, 64); err == nil && v > 0 {
			page = v
		}
	}
	var pages uint64
	found := 0
	sc := bufio.NewScanner(strings.NewReader(raw))
	for sc.Scan() {
		name, value, ok := strings.Cut(sc.Text(), ":")
		if !ok {
			continue
		}
		switch strings.TrimSpace(name) {
		case "Pages active", "Pages wired down", "Pages occupied by compressor":
			if v, err := strconv.ParseUint(strings.TrimSuffix(strings.TrimSpace(value), "."), 10, 64); err == nil {
				pages += v
				found++
			}
		}
	}
	return pages * page, found > 0
}
