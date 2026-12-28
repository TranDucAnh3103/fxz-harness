//go:build !linux

package webhook

func readPathUsagePct(_ string) (usedBytes, totalBytes uint64, pct float64, ok bool) {
	return 0, 0, 0, false
}
