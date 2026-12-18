# Versioning and release

Read before a release: raising the version number, the changelog and release notes, the tag, packaging with `tools/release`, and the post-deployment check.

In this project a release is the build that is deployed to the production server, and every release changes the version number. The version number follows Semantic Versioning (`MAJOR.MINOR.PATCH`) and has one source: `internal/version/VERSION` (embedded at build time into the server and the client).

## Which digit to raise

- A feature change (including a behaviour change or a structure migration) raises MINOR and resets PATCH to zero.
- A bug-only fix raises PATCH.
- MAJOR is raised only when the maintainer decides, never automatically because of an incompatible change.
- A released version number is never changed. Commits between two releases do not change `VERSION`; record their user-visible changes under "Unreleased" in the changelog.

## Release procedure

1. Change `VERSION`.
2. In `CHANGELOG.md` and `CHANGELOG.zh-CN.md` turn the "Unreleased" / "未发布" section into `## X.Y.Z - YYYY-MM-DD` and complete it.
3. Rewrite `RELEASE-NOTES.md` and `RELEASE-NOTES.zh-CN.md` with the titles `# kaze-sync X.Y.Z release notes` and `# kaze-sync X.Y.Z 发布说明`; the release notes of older versions stay in their tags.
4. Run `go run ./tools/pubcheck` and fix every hit (see `AGENTS.md`).
5. Run `go test ./internal/version` (it checks that `VERSION` matches the newest entry of the four documents) and all the corresponding tests.
6. Commit.
7. Tag `X.Y.Z`: the bare version without `v`, and the GitHub Release title is also `X.Y.Z`. The `vX.Y.Z` tags already published for 0.8.1 and earlier stay as they are.
8. Package with `go run ./tools/release` (next section), then deploy with the installer it produced (sections "部署" and "升级" of `docs/operations.md`).
9. Check after the deployment: service status, logs, one spot-check restore, and two-way sync of the `kaze-test` test folder (its mapped path is in the maintainer's own project rules, outside this repository). The new version number appears at the top left of a page after login; the login page does not show it (static resources carry no version number). Without logging in, check the sha256 of the server binary and the output of `--version`.

## Packaging with `tools/release`

- Run `go run ./tools/release` in the source root of the tag. It writes `dist/X.Y.Z/` (ignored by Git) according to `internal/version/VERSION`:
  - `kaze-sync-X.Y.Z-linux-amd64.tar.gz` with the server and the client;
  - `kaze-sync-X.Y.Z-windows-amd64.zip` with the client and the windowless agent;
  - three installers (design 9.5): `kaze-sync-server-X.Y.Z-linux-amd64.sh` (the server, with the two client installer packages), `kaze-sync-client-X.Y.Z-linux-amd64.sh` and `kaze-sync-client-X.Y.Z-windows-amd64-setup.exe`;
  - `SHA256SUMS`, covering all five files.
- Build order: the client binaries first, then the client installer packages, last the server installer; the installers are reproducible too. The release test checks that the PE subsystem of the agent exe is 2 and runs the sh wrapper under dash with a fake payload.
- The tool uses the local Go toolchain and the cached modules and stops when a dependency is missing; it does not download. The first `go run` itself may also set `GOTOOLCHAIN=local GOPROXY=off GOSUMDB=off`.
- The build is fixed: `CGO_ENABLED=0`, `-trimpath`, `-buildvcs=false` and the link flags; archives are sorted by file name with fixed timestamps and permissions. The same source with the same Go toolchain can be rebuilt and compared against `SHA256SUMS` (`sha256sum -c SHA256SUMS`).
- For an old tag: `go run ./tools/release -source <source directory> -out <output directory>`.
- The command prints, and does not execute, the `gh release create` upload command with `--verify-tag`. With the default output directory it also deletes the `dist/X.Y.Z` directories (and old `dist/vX.Y.Z` ones) that rank before the newest two versions by version number; a version for which `gh release view` finds no release on GitHub is kept with a notice, and so is one that cannot be looked up (no `gh`, no network).
- After the maintainer has checked, the packages and checksums are uploaded to Releases of the public GitHub repository. The local `dist/` is not committed. Deploy the binaries of this packaging run.
