//go:build linux

package webhook

import "syscall"

func readPathUsagePct(dir string) (usedBytes, totalBytes uint64, pct float64, ok bool) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil || st.Blocks == 0 {
		return 0, 0, 0, false
	}
	bsize := uint64(st.Bsize)
	total := st.Blocks * bsize
	free := st.Bavail * bsize
	if total == 0 {
		return 0, 0, 0, false
	}
	used := uint64(0)
	if total > free {
		used = total - free
	}
	return used, total, float64(used) * 100.0 / float64(total), true
}
