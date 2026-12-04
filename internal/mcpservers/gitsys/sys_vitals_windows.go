//go:build windows

package gitsys

import (
	"context"
	"os"
)

// SystemVitals reports simulated homeserver vitals during local Windows development.
type SystemVitals struct {
	Platform         string            `json:"platform"`
	Hostname         string            `json:"hostname"`
	LoadAvg          string            `json:"load_avg"`
	RAMTotalMiB      uint64            `json:"ram_total_mib"`
	RAMAvailMiB      uint64            `json:"ram_avail_mib"`
	SwapTotalMiB     uint64            `json:"swap_total_mib"`
	SwapFreeMiB      uint64            `json:"swap_free_mib"`
	DiskRootUsedPct  float64           `json:"disk_root_used_pct"`
	SystemdServices  map[string]string `json:"systemd_services,omitempty"`
	DockerContainers map[string]string `json:"docker_containers,omitempty"`
}

// ReadSystemVitals returns mock vitals on Windows so local dev never fails on /proc or systemctl.
func ReadSystemVitals(_ context.Context, includeServices, includeDocker bool) (SystemVitals, error) {
	host, _ := os.Hostname()
	v := SystemVitals{
		Platform:        "windows-dev-mock",
		Hostname:        host,
		LoadAvg:         "0.08 0.05 0.01",
		RAMTotalMiB:     3594,
		RAMAvailMiB:     2310,
		SwapTotalMiB:    3584,
		SwapFreeMiB:     3583,
		DiskRootUsedPct: 5.0,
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
