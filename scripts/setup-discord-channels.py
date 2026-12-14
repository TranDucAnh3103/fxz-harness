#!/usr/bin/env python3
"""Idempotently create the 4 FXZ harness Discord categories and 10 channels for any Guild,
and generate a matching discord-policy.json + secrets.env snippet.

Uses Python standard library only. Requires a Discord Bot Token with:
  - Manage Channels (to create categories/channels or set topics)
  - View Channels / Send Messages / Manage Messages

Example:
  export DISCORD_BOT_TOKEN="..."
  python3 scripts/setup-discord-channels.py \
      --guild-id 123456789012345678 \
      --out-policy /opt/harness-agent/config/discord-policy.json
"""

from __future__ import annotations

import argparse
import json
import os
import sys
import time
import urllib.error
import urllib.request
from typing import Any

API_BASE = "https://discord.com/api/v10"

CATEGORIES: list[dict[str, Any]] = [
    {
        "name": "TRUNG TÂM ĐIỀU HÀNH",
        "channels": [
            {
                "key": "chung",
                "name": "chung",
                "topic": "Trò chuyện tự nhiên, tự học & các lệnh tổng quát (/weather, /jira, /lark, /memory)",
                "commands": [
                    "weather", "set-weather", "jira", "lark", "save-note", "notes",
                    "memory", "forget", "reflect", "memo-search", "quota", "clear-chat", "fxz",
                ],
            },
            {
                "key": "lenh",
                "name": "lệnh",
                "topic": "Kênh trung tâm chạy toàn bộ 53 lệnh nhanh FXZ harness",
                "commands": [
                    "check-server", "ram", "services", "docker", "tunnels", "weather", "set-weather",
                    "daily-report", "morning", "evening", "jira", "lark",
                    "watch-repo", "unwatch-repo", "watch-pr", "unwatch-pr", "list-watch", "pr-review", "pr-limit",
                    "save-note", "notes", "memory", "forget", "reflect",
                    "np-set-pin", "np-unlock", "np-lock", "np-status", "np-metrics", "np-audit", "np-logs",
                    "vps-start", "vps-restart", "vps-boot-history", "quota",
                    "google-connect", "yt-my-playlists", "yt-watch", "yt-unwatch", "yt-list", "yt-sync",
                    "wl-connect", "wl-import", "wl-list", "wl-stats",
                    "memo-connect", "memo-accounts", "memo-search", "memo-list", "memo-read", "memo-add",
                    "clear-chat", "fxz",
                ],
            },
            {
                "key": "thong-bao",
                "name": "thong-bao",
                "topic": "Release notes phiên bản mới FXZ harness & cảnh báo quota 9Router",
                "commands": ["quota", "check-server", "clear-chat", "fxz"],
            },
        ],
    },
    {
        "name": "BÁO CÁO & CÔNG VIỆC",
        "channels": [
            {
                "key": "daily-report",
                "name": "daily-report",
                "topic": "Báo cáo sáng 06:00 & tổng kết tối 18:30 (Thời tiết, Jira, Lark, Server, Tunnels)",
                "commands": ["daily-report", "morning", "evening", "weather", "jira", "lark", "quota", "clear-chat", "fxz"],
            },
            {
                "key": "reivew-pr",
                "name": "reivew-pr",
                "topic": "Theo dõi & thông báo PR/commit GitHub (chỉ thông báo trạng thái, không review code)",
                "commands": ["watch-repo", "unwatch-repo", "watch-pr", "unwatch-pr", "list-watch", "pr-review", "pr-limit", "clear-chat", "fxz"],
            },
        ],
    },
    {
        "name": "HẠ TẦNG & KHỞI ĐỘNG VPS",
        "channels": [
            {
                "key": "check-server",
                "name": "check-server",
                "topic": "Kiểm tra RAM, Swap, CPU Load, Disk, systemd, Docker & Quick Tunnels",
                "commands": ["check-server", "ram", "services", "docker", "tunnels", "weather", "quota", "clear-chat", "fxz"],
            },
            {
                "key": "khoi-dong-vps",
                "name": "khoi-dong-vps",
                "topic": "Báo cáo tự động sau khi VPS bật lại & điều khiển khởi động dịch vụ bằng ngôn ngữ tự nhiên",
                "commands": ["vps-start", "vps-restart", "vps-boot-history", "np-set-pin", "np-unlock", "np-lock", "check-server", "tunnels", "clear-chat", "fxz"],
            },
            {
                "key": "nodepilot",
                "name": "nodepilot",
                "topic": "Giám sát & điều khiển NodePilot (Root PIN 6 số, phiên 30 ngày)",
                "commands": [
                    "np-set-pin", "np-unlock", "np-lock", "np-status", "np-metrics", "np-audit", "np-logs",
                    "vps-start", "vps-restart", "vps-boot-history", "quota", "clear-chat", "fxz",
                ],
            },
        ],
    },
    {
        "name": "HỆ SINH THÁI DỰ ÁN",
        "channels": [
            {
                "key": "wavelink",
                "name": "wavelink",
                "topic": "Quản lý WaveLink Audio & tự động import video từ playlist YouTube theo dõi",
                "commands": [
                    "google-connect", "yt-my-playlists", "yt-watch", "yt-unwatch", "yt-list", "yt-sync",
                    "wl-connect", "wl-import", "wl-list", "wl-stats", "clear-chat", "fxz",
                ],
            },
            {
                "key": "memostack",
                "name": "memostack",
                "topic": "Kết nối đa tài khoản, tra cứu & lưu ghi chú MemoStack (tự ẩn dữ liệu nhạy cảm)",
                "commands": ["memo-connect", "memo-accounts", "memo-search", "memo-list", "memo-read", "memo-add", "clear-chat", "fxz"],
            },
        ],
    },
]


def discord_request(method: str, path: str, token: str, payload: dict[str, Any] | None = None) -> Any:
    url = f"{API_BASE}{path}"
    data = json.dumps(payload).encode("utf-8") if payload is not None else None
    req = urllib.request.Request(url, data=data, method=method)
    req.add_header("Authorization", f"Bot {token}")
    req.add_header("User-Agent", "fxz-harness-bootstrap/1.0")
    if data is not None:
        req.add_header("Content-Type", "application/json")

    for attempt in range(4):
        try:
            with urllib.request.urlopen(req, timeout=20) as resp:
                raw = resp.read().decode("utf-8")
                return json.loads(raw) if raw else None
        except urllib.error.HTTPError as err:
            body = err.read().decode("utf-8", errors="replace")
            if err.code == 429 and attempt < 3:
                retry_after = 1.5
                try:
                    retry_after = float(json.loads(body).get("retry_after", 1.5))
                except Exception:
                    pass
                time.sleep(min(retry_after + 0.2, 10.0))
                continue
            raise RuntimeError(f"Discord API {method} {path} -> HTTP {err.code}: {body}") from err


def main() -> int:
    parser = argparse.ArgumentParser(description="Create FXZ harness Discord categories/channels & emit discord-policy.json")
    parser.add_argument("--guild-id", required=True, help="Target Discord Guild (Server) ID")
    parser.add_argument("--token-env", default="DISCORD_BOT_TOKEN", help="Env var holding the Discord Bot token (default: DISCORD_BOT_TOKEN)")
    parser.add_argument("--out-policy", default="discord-policy.json", help="Output path for generated discord-policy.json")
    parser.add_argument("--dry-run", action="store_true", help="Print planned changes without calling Discord POST/PATCH")
    args = parser.parse_args()

    token = os.environ.get(args.token_env, "").strip()
    if not token and not args.dry_run:
        print(f"ERROR: Environment variable {args.token_env} is empty.", file=sys.stderr)
        return 1

    existing: list[dict[str, Any]] = []
    if token:
        existing = discord_request("GET", f"/guilds/{args.guild_id}/channels", token) or []

    existing_categories = {
        ch["name"].strip().lower(): ch
        for ch in existing
        if ch.get("type") == 4
    }
    existing_text = {
        ch["name"].strip().lower(): ch
        for ch in existing
        if ch.get("type") == 0
    }

    protected_channels: dict[str, str] = {}
    allowed_commands_by_channel: dict[str, list[str]] = {}
    channel_ids_by_key: dict[str, str] = {}

    for cat in CATEGORIES:
        cat_name = cat["name"]
        cat_obj = existing_categories.get(cat_name.lower())
        if cat_obj is None:
            if args.dry_run:
                cat_id = f"DRY_RUN_CAT_{cat_name}"
                print(f"[DRY-RUN] Would create category: {cat_name}")
            else:
                cat_obj = discord_request(
                    "POST",
                    f"/guilds/{args.guild_id}/channels",
                    token,
                    {"name": cat_name, "type": 4},
                )
                cat_id = cat_obj["id"]
                print(f"[CREATED] Category '{cat_name}' -> {cat_id}")
        else:
            cat_id = cat_obj["id"]
            print(f"[REUSED]  Category '{cat_name}' -> {cat_id}")

        for ch in cat["channels"]:
            ch_name = ch["name"]
            ch_key = ch["key"]
            ch_obj = existing_text.get(ch_name.lower())
            if ch_obj is None:
                if args.dry_run:
                    ch_id = f"DRY_RUN_CH_{ch_key}"
                    print(f"  [DRY-RUN] Would create #{ch_name} under '{cat_name}'")
                else:
                    ch_obj = discord_request(
                        "POST",
                        f"/guilds/{args.guild_id}/channels",
                        token,
                        {
                            "name": ch_name,
                            "type": 0,
                            "parent_id": cat_id,
                            "topic": ch["topic"],
                        },
                    )
                    ch_id = ch_obj["id"]
                    print(f"  [CREATED] #{ch_name} -> {ch_id}")
            else:
                ch_id = ch_obj["id"]
                if not args.dry_run and ch_obj.get("parent_id") != cat_id:
                    discord_request(
                        "PATCH",
                        f"/channels/{ch_id}",
                        token,
                        {"parent_id": cat_id, "topic": ch["topic"]},
                    )
                    print(f"  [MOVED]   #{ch_name} -> {ch_id} (category '{cat_name}')")
                else:
                    print(f"  [REUSED]  #{ch_name} -> {ch_id}")

            channel_ids_by_key[ch_key] = ch_id
            protected_channels[ch_id] = f"#{ch_name}"
            allowed_commands_by_channel[ch_id] = ch["commands"]

    policy = {
        "guild_id": args.guild_id,
        "protected_channels": protected_channels,
        "allowed_commands_by_channel": allowed_commands_by_channel,
    }

    if not args.dry_run:
        out_dir = os.path.dirname(os.path.abspath(args.out_policy))
        os.makedirs(out_dir, exist_ok=True)
        with open(args.out_policy, "w", encoding="utf-8") as fh:
            json.dump(policy, fh, indent=2, ensure_ascii=False)
            fh.write("\n")
        print(f"\n[OK] Wrote discord-policy.json to {args.out_policy}")

    print("\n# Paste these channel IDs into /opt/harness-agent/config/harness.env:")
    print(f"DISCORD_NOTIFY_CHANNEL_ID={channel_ids_by_key.get('reivew-pr', '')}")
    print(f"DISCORD_ANNOUNCE_CHANNEL_ID={channel_ids_by_key.get('thong-bao', '')}")
    print(f"DISCORD_BOOT_CHANNEL_ID={channel_ids_by_key.get('khoi-dong-vps', '')}")
    print(f"DISCORD_WAVELINK_CHANNEL_ID={channel_ids_by_key.get('wavelink', '')}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
