package gitsys

import (
	"math"
	"strconv"
	"strings"
)

// SystemVitals reports homeserver310306 hardware and service health.
type SystemVitals struct {
	Platform         string            `json:"platform"`
	Hostname         string            `json:"hostname"`
	CPUUsedPct       float64           `json:"cpu_used_pct"`
	CPUCores         int               `json:"cpu_cores"`
	RAMTotalMiB      uint64            `json:"ram_total_mib"`
	RAMUsedMiB       uint64            `json:"ram_used_mib"`
	RAMAvailMiB      uint64            `json:"ram_avail_mib"`
	RAMUsedPct       float64           `json:"ram_used_pct"`
	SwapTotalMiB     uint64            `json:"swap_total_mib"`
	SwapFreeMiB      uint64            `json:"swap_free_mib"`
	DiskUsedGiB      float64           `json:"disk_used_gib"`
	DiskTotalGiB     float64           `json:"disk_total_gib"`
	DiskUsedPct      float64           `json:"disk_used_pct"`
	SystemdServices  map[string]string `json:"systemd_services,omitempty"`
	DockerContainers map[string]string `json:"docker_containers,omitempty"`
}

func round1(v float64) float64 {
	return math.Round(v*10) / 10
}

func parseProcStatCPUTicks(raw string) (total, idle uint64, ok bool) {
	for _, line := range strings.Split(raw, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 5 || fields[0] != "cpu" {
			continue
		}
		limit := len(fields) - 1
		if limit > 8 {
			limit = 8
		}
		var vals [9]uint64
		for i := 1; i <= limit; i++ {
			v, err := strconv.ParseUint(fields[i], 10, 64)
			if err != nil {
				return 0, 0, false
			}
			vals[i] = v
			total += v
		}
		idle = vals[4]
		if limit >= 5 {
			idle += vals[5] // idle + iowait
		}
		return total, idle, total > 0
	}
	return 0, 0, false
}

func computeCPUUsagePct(total1, idle1, total2, idle2 uint64) float64 {
	if total2 <= total1 {
		return 0
	}
	totalDelta := total2 - total1
	var idleDelta uint64
	if idle2 > idle1 {
		idleDelta = idle2 - idle1
	}
	if idleDelta >= totalDelta {
		return 0
	}
	pct := float64(totalDelta-idleDelta) * 100.0 / float64(totalDelta)
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	return round1(pct)
}
