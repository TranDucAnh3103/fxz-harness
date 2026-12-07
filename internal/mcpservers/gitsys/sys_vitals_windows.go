//go:build windows

package gitsys

import (
	"context"
	"os"
)

// ReadCPUUsagePct returns simulated CPU usage percentage on Windows local dev.
func ReadCPUUsagePct(_ context.Context) float64 {
	return 8.5
}

// ReadSystemVitals returns mock vitals on Windows so local dev never fails on /proc or systemctl.
func ReadSystemVitals(_ context.Context, includeServices, includeDocker bool) (SystemVitals, error) {
	host, _ := os.Hostname()
	v := SystemVitals{
		Platform:     "windows-dev-mock",
		Hostname:     host,
		CPUUsedPct:   8.5,
		CPUCores:     2,
		RAMTotalMiB:  3594,
		RAMUsedMiB:   1284,
		RAMAvailMiB:  2310,
		RAMUsedPct:   35.7,
		SwapTotalMiB: 3584,
		SwapFreeMiB:  3583,
		DiskUsedGiB:  16.0,
		DiskTotalGiB: 291.0,
		DiskUsedPct:  5.5,
	}
	if includeServices {
		v.SystemdServices = map[string]string{
			"tunnel-wavelink.service":  "active (mock)",
			"tunnel-memostack.service": "active (mock)",
			"tunnel-nodepilot.service": "active (mock)",
		}
	}
	if includeDocker {
		v.DockerContainers = map[string]string{
			"wavelink-backend": "Up (mock)",
			"memostack-api":    "Up (mock)",
		}
	}
	return v, nil
}
