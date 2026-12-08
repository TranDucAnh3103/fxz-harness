//go:build linux

package gitsys

import (
	"context"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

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

// ReadCPUUsagePct samples /proc/stat twice over 200ms to measure live CPU usage percentage.
func ReadCPUUsagePct(ctx context.Context) float64 {
	raw1, err1 := os.ReadFile("/proc/stat")
	if err1 == nil {
		if total1, idle1, ok1 := parseProcStatCPUTicks(string(raw1)); ok1 {
			timer := time.NewTimer(200 * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
			case <-timer.C:
				if raw2, err2 := os.ReadFile("/proc/stat"); err2 == nil {
					if total2, idle2, ok2 := parseProcStatCPUTicks(string(raw2)); ok2 && total2 > total1 {
						return computeCPUUsagePct(total1, idle1, total2, idle2)
					}
				}
			}
		}
	}

	if loadRaw, err := os.ReadFile("/proc/loadavg"); err == nil {
		fields := strings.Fields(string(loadRaw))
		if len(fields) >= 1 {
			if load1, parseErr := strconv.ParseFloat(fields[0], 64); parseErr == nil {
				cores := runtime.NumCPU()
				if cores < 1 {
					cores = 1
				}
				pct := load1 / float64(cores) * 100.0
				if pct > 100.0 {
					pct = 100.0
				}
				if pct < 0 {
					pct = 0
				}
				return round1(pct)
			}
		}
	}
	return 0
}

// ReadSystemVitals reads /proc, disk stats, systemd units, and docker container states on Linux.
func ReadSystemVitals(ctx context.Context, includeServices, includeDocker bool) (SystemVitals, error) {
	host, _ := os.Hostname()
	v := SystemVitals{
		Platform:   "linux",
		Hostname:   host,
		CPUCores:   runtime.NumCPU(),
		CPUUsedPct: ReadCPUUsagePct(ctx),
	}

	if memRaw, err := os.ReadFile("/proc/meminfo"); err == nil {
		parseProcMeminfo(string(memRaw), &v)
	}
	if v.RAMTotalMiB > 0 {
		if v.RAMTotalMiB >= v.RAMAvailMiB {
			v.RAMUsedMiB = v.RAMTotalMiB - v.RAMAvailMiB
		}
		v.RAMUsedPct = round1(float64(v.RAMUsedMiB) * 100.0 / float64(v.RAMTotalMiB))
	}

	var st syscall.Statfs_t
	if err := syscall.Statfs("/", &st); err == nil && st.Blocks > 0 {
		bsize := uint64(st.Bsize)
		totalBytes := st.Blocks * bsize
		usedBytes := (st.Blocks - st.Bfree) * bsize
		const gib = 1024.0 * 1024.0 * 1024.0
		v.DiskTotalGiB = round1(float64(totalBytes) / gib)
		v.DiskUsedGiB = round1(float64(usedBytes) / gib)
		v.DiskUsedPct = round1(float64(st.Blocks-st.Bfree) * 100.0 / float64(st.Blocks))
	}

	if includeServices {
		v.SystemdServices = make(map[string]string, len(defaultWatchedServices))
		cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		args := append([]string{"is-active"}, defaultWatchedServices...)
		out, sysErr := exec.CommandContext(cctx, "systemctl", args...).Output()
		cancel()
		rawOut := strings.TrimSpace(string(out))
		lines := strings.Split(rawOut, "\n")
		for i, unit := range defaultWatchedServices {
			state := "inactive"
			if sysErr != nil && rawOut == "" {
				state = "unknown"
			} else if i < len(lines) {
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
