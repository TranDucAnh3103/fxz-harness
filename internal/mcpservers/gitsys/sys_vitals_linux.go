//go:build linux

package gitsys

import (
	"context"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// SystemVitals reports homeserver310306 hardware and service health.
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

var defaultWatchedServices = []string{
	"9router.service",
	"picoclaw.service",
	"webhook-bridge.service",
	"tunnel-wavelink.service",
	"tunnel-memostack.service",
	"tunnel-nodepilot.service",
	"hscc-api.service",
	"mysql.service",
}

// ReadSystemVitals reads /proc, disk stats, systemd units, and docker container states on Linux.
func ReadSystemVitals(ctx context.Context, includeServices, includeDocker bool) (SystemVitals, error) {
	host, _ := os.Hostname()
	v := SystemVitals{
		Platform: "linux",
		Hostname: host,
	}

	if loadRaw, err := os.ReadFile("/proc/loadavg"); err == nil {
		fields := strings.Fields(string(loadRaw))
		if len(fields) >= 3 {
			v.LoadAvg = strings.Join(fields[:3], " ")
		}
	}

	if memRaw, err := os.ReadFile("/proc/meminfo"); err == nil {
		parseProcMeminfo(string(memRaw), &v)
	}

	var st syscall.Statfs_t
	if err := syscall.Statfs("/", &st); err == nil && st.Blocks > 0 {
		used := st.Blocks - st.Bfree
		v.DiskRootUsedPct = float64(used) * 100.0 / float64(st.Blocks)
	}

	if includeServices {
		v.SystemdServices = make(map[string]string, len(defaultWatchedServices))
		cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		args := append([]string{"is-active"}, defaultWatchedServices...)
		out, _ := exec.CommandContext(cctx, "systemctl", args...).Output()
		cancel()
		lines := strings.Split(strings.TrimSpace(string(out)), "\n")
		for i, unit := range defaultWatchedServices {
			state := "inactive"
			if i < len(lines) {
				if s := strings.TrimSpace(lines[i]); s != "" {
					state = s
				}
			}
			v.SystemdServices[unit] = state
		}
	}

	if includeDocker {
		cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		out, err := exec.CommandContext(cctx, "docker", "ps", "--format", "{{.Names}}={{.Status}}").Output()
		cancel()
		if err != nil {
			cctx2, cancel2 := context.WithTimeout(ctx, 3*time.Second)
			out, err = exec.CommandContext(cctx2, "sudo", "-n", "/usr/bin/docker", "ps", "--format", "{{.Names}}={{.Status}}").Output()
			cancel2()
		}
		if err == nil {
			v.DockerContainers = make(map[string]string)
			for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
				if name, status, ok := strings.Cut(line, "="); ok {
					v.DockerContainers[name] = status
				}
			}
		}
	}

	return v, nil
}

func parseProcMeminfo(raw string, v *SystemVitals) {
	for _, line := range strings.Split(raw, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		kb, err := strconv.ParseUint(fields[1], 10, 64)
		if err != nil {
			continue
		}
		switch fields[0] {
		case "MemTotal:":
			v.RAMTotalMiB = kb / 1024
		case "MemAvailable:":
			v.RAMAvailMiB = kb / 1024
		case "SwapTotal:":
			v.SwapTotalMiB = kb / 1024
		case "SwapFree:":
			v.SwapFreeMiB = kb / 1024
		}
	}
}
