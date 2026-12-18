# kaze-sync

Self-hosted file sync service: the server `kaze-syncd` on OpenWrt or regular Linux (systemd, OpenRC), and the clients `kaze-syncc` for Windows and Linux. The design is in `docs/design.md` and the implementation plan in `docs/plan.md`; both are Simplified Chinese. Before starting work read the sections "首要目标" and "轻量原则" of `docs/design.md` plus the design and plan sections that concern your task (find them with `grep`), then go by the actual code. If this machine has private rules of its own, read them too.

Rules that apply to every task:

- **Primary goal: low CPU, low memory, low traffic**: this is the biggest distinguishing feature of this project. Design and implementation make their trade-offs for it first. The server targets a machine with 512 MB of memory. Details are in the section "首要目标" at the start of `docs/design.md`. In each milestone measure the resident memory, idle CPU and sync traffic of both ends and record the result in the verification report; when a new feature clearly increases any of them, discuss it with the maintainer first.
- **Lightweight principle**: every feature, page, command, configuration item and table must be directly required by one of the user needs listed in the section "轻量原则" of `docs/design.md`; otherwise it is not built. A problem that one mechanism can solve does not get two.
- **Settle the design before building**: before changing the design (protocol, table structure, conflict and version semantics, security), discuss it with the maintainer and update `docs/design.md`. Milestone content follows `docs/plan.md`.
- **Pre-publication check**: `go run ./tools/pubcheck` runs in the release flow (`docs/agents/release.md`); fix every hit it reports. It catches personal notes, local machine paths and private project names.
- **Temporary files**: put them in `.tmp/` inside the repository (already ignored by Git), and delete them once they are no longer needed. Test `TMPDIR` is the exception: see `docs/agents/development.md`.

Read the rule document before the task it names:

| Before | Read |
|---|---|
| writing or running tests, building, committing code, changing the Go version | `docs/agents/development.md` |
| a milestone end, a release, or the periodic test cleanup (deep simulation and model-check runs) | `docs/agents/development.md` and `docs/agents/deep-tests.md` |
| a release: version number, changelog, release notes, tag, `tools/release` | `docs/agents/release.md` |
| writing or changing a document, Web UI text or a translation | `docs/agents/documents.md` |
| running `tools/adminstatus` or the e2e `-wc` drill against a live server | `docs/agents/server-tools.md` |
