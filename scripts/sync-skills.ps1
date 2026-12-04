<#
.SYNOPSIS
    Syncs canonical skills from .agents/skills/ to .claude/skills/ so both
    Antigravity/Gemini/Codex and Claude Code stay 100% in sync on Windows without symlinks.
#>
[CmdletBinding()]
param()

$ErrorActionPreference = "Stop"

$RepoRoot = Split-Path -Parent $PSScriptRoot
$SourceDir = Join-Path $RepoRoot ".agents\skills"
$TargetDir = Join-Path $RepoRoot ".claude\skills"

if (-not (Test-Path $SourceDir)) {
    throw "Source skills directory not found: $SourceDir"
}

if (Test-Path $TargetDir) {
    Remove-Item -Recurse -Force $TargetDir
}

New-Item -ItemType Directory -Path $TargetDir -Force | Out-Null
Copy-Item -Path (Join-Path $SourceDir "*") -Destination $TargetDir -Recurse -Force

$Synced = Get-ChildItem -Directory $TargetDir | Select-Object -ExpandProperty Name
Write-Host "Synced $($Synced.Count) skills from .agents/skills -> .claude/skills: $($Synced -join ', ')"
