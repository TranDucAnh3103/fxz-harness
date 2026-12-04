---
name: homeserver-deploy
description: >-
  Deploys, configures, monitors, and rolls back harness-agent on homeserver310306
  (Ubuntu 24.04.5 LTS via Tailscale SSH) using systemd, atomic symlinks, and
  Cloudflare Tunnel. Use when editing deploy/*, systemd units, tunnel scripts,
  or troubleshooting live deployments on the homeserver.
---

# Homeserver Deployment & Operations (`homeserver310306`)

Reference specs: [08-homeserver-deployment-and-networking.md](../../../docs/08-homeserver-deployment-and-networking.md) and [09-cicd-and-release-pipeline.md](../../../docs/09-cicd-and-release-pipeline.md).

## Host & Port Constraints

* **SSH:** `ssh homeserver` (`100.123.94.61`, user `stephen`, key `id_ed25519`).
* **Port Allocation:** Bind `harness-agent` strictly to `127.0.0.1:8090`. Do NOT use `8080` (WaveLink), `8088` (MemoStack), `17880` (NodePilot), `3306` (MySQL), `80` (Host Nginx), or `22` (SSH).
* **Directories:**
  * Releases & atomic symlink: `/opt/harness-agent/releases/<version>` & `/opt/harness-agent/current`
  * Config & secrets: `/etc/harness-agent/config.yaml`, `/etc/harness-agent/secrets.env` (`chmod 600`)
  * Data: `/var/lib/harness-agent/agent.db`
* **Resource Limits (`harness-agent.service`):** `GOMEMLIMIT=65MiB`, `GOGC=50`, `MemoryHigh=95M`, `MemoryMax=128M`, `CPUQuota=80%`.

## Steps

1. Build `GOAMD64=v1 CGO_ENABLED=0` binaries (see `go-p6200-build` skill).
2. Upload release tarball to `/opt/harness-agent/releases/<version>/` and verify SHA256 checksum.
3. Run atomic symlink swap (`ln -sfn ... current.tmp && mv -Tf current.tmp current`), restart `systemd`, and verify `http://127.0.0.1:8090/healthz` within 15s (auto-rollback to previous `current` target on failure).
4. If using Cloudflare Quick Tunnel instead of Named Tunnel, check the current URL with `ssh homeserver "~/get-tunnels.sh"` after service/host restarts.

## Validation

Run from Windows PowerShell over Tailscale:
```powershell
ssh homeserver "systemctl status harness-agent --no-pager; curl -fsS http://127.0.0.1:8090/healthz; ps -eo pid,ppid,rss,comm --sort=-rss | grep -E 'harness|mcp-'"
```
Confirm total RSS across `harness-agent` and the 3 `mcp-*` child processes is `< 100 MiB`.
