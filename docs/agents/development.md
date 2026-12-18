# Development and verification

Read before writing or running tests, building, committing, or changing the Go version. Deep runs (simulation, crash points, model check) are in `docs/agents/deep-tests.md`.

## Repository layout

`cmd/kaze-syncd`, `cmd/kaze-syncc`, `internal/server` (with the `web/` templates and static files), `internal/client` (engine core, scan, pull, agent loop, `fs`, `place`, `watch`), `internal/ignore`, `internal/blobstore`, `internal/proto` (protocol types, block size, path rules), `e2e/` (with `e2e/vm/`), `tools/` (`adminstatus`, `fontsubset`, `pubcheck`, `release`, `statecopy`). Assume no other layers.

## Which tests to run

- Unit tests on Linux: `go test ./...` in WSL (the differential tests need `git`). While developing, run the packages or cases that match the change (`go test ./internal/server/...`, `-run`).
- Before delivery, run the full suite once more only when the change touches the client, the protocol or a shared package; the same holds for an incremental delivery in the middle of a milestone. The client end-to-end tests take the longest. Only a commit may wait for the relevant tests (see "Commits and milestone end").
- Unit tests on Windows: in WSL run `GOOS=windows go test -c -o <directory on the Windows disk>/ ./internal/...`, then run the executables through interop so that their temporary directory is on NTFS. With several packages `-o` must be a directory and each package produces `<package>.test.exe`; for one package `-o <directory>/x.test.exe ./internal/<package>` also works. Executables are not subject to the PowerShell execution policy.
- Server binary: `CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build ./cmd/kaze-syncd`.
- End-to-end: `go run ./e2e -config <path>`.

## Test conventions

- A full `go test ./... -count=1` with `TMPDIR=/tmp` (tmpfs in WSL) writes about 34 MB to the block devices in total (`internal/client` about 29 MB, `internal/server` about 2 MB, each other package under 1 MB), swaps out about 7 MB, and `t.TempDir` on tmpfs peaks at about 0.35 GB.
- Register a cleanup that captures a simulation or test environment with `cleanupOnce`, not with `t.Cleanup` directly: `testing` keeps a finished `t.Cleanup` closure in the subtest's cleanup list, so the closure pinned the whole simulation through the server clock (`sim.srvNow`), and the simulation (HTML templates parsed again each time, the in-memory filesystem) stayed unreleased even after the parallel subtests ended. `cleanupOnce` lets go of the closure after it has run.
- Keep `TMPDIR` out of `/home`: `TestInstallOnOtherLinux` needs ProtectHome to be in effect, and a `/home` path would turn tmpfs writes into real disk writes.

## Commits and milestone end

- At the end of a milestone the full unit and simulation tests are green, the end-to-end scenarios pass, and the milestone is committed once.
- Inside a milestone, commit in small steps and run the relevant tests before each commit. Only a commit may defer the full unit tests and the end-to-end tests to the end of the milestone; the full-suite run before delivery still follows "Which tests to run".

## Go version

The Go version is the `go` line of `go.mod`. When raising it, update the statement in section 10 of `docs/design.md` and in the user manual (both language versions) in the same change.
