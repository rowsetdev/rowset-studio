# rowset-studio

The Rowset product: `rowset-core/` (Go: Core service, `rowsetsh` shell, sqlguard policies, row backups, audit, scheduler) and `rowset-studio/` (React + Vite browser Studio). Orientation: README.md, docs/features.md (inventory and limits), docs/usage.md, CONTRIBUTING.md.

## Rules
- Code, comments, commit messages, docs and UI text are in English.
- Keep the structure: Go code in rowset-core/, Studio code in rowset-studio/, scripts in scripts/, user docs in docs/. No one-off notes, run logs or scratch files in the repo.
- Every change runs its tests before commit: Go tests in rowset-core, Studio unit tests and lint in rowset-studio, the e2e/ script that covers the change.
- Push is disabled in this clone (`no-push`); every push, tag and release needs the owner's OK.
- Workspace notes, logs (gzipped) and the Codex handover live outside the repo (maintainer's workspace); this file only describes the repo.
