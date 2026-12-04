# CLAUDE.md

@AGENTS.md

## Claude Code Specific Notes

* **Skills Location:** Project skills are mirrored under `.claude/skills/<skill-name>/SKILL.md` (canonical source in `.agents/skills/`). If you edit any skill, run `pwsh -File scripts/sync-skills.ps1` (or `powershell -ExecutionPolicy Bypass -File scripts/sync-skills.ps1`) to keep both directories identical.
* **Architecture Docs:** Read relevant files in `docs/01..10` before proposing structural changes.
* **Editing Discipline:** Keep functions small and single-purpose. After editing Go files, always run `go vet ./...`, `go test -race -count=1 ./...`, and verify `GOAMD64=v1` cross-compilation.
