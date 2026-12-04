# GEMINI.md

This workspace uses [AGENTS.md](./AGENTS.md) as the Single Source of Truth for project architecture, constraints, and coding standards.

## Gemini / Antigravity Specific Notes

* **Skills Discovery:** Project skills live in `.agents/skills/<skill-name>/SKILL.md` and are loaded progressively on demand.
* **Context Economy:** Do not duplicate `AGENTS.md` rules here. Read specific sections of `docs/01..10` only when implementing or auditing the corresponding subsystem.
* **Verification:** Never mark a build or deployment step complete without running `go test -race -count=1 ./...` and checking `GOAMD64=v1 CGO_ENABLED=0` static build output.
