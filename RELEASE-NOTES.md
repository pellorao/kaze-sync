# kaze-sync v0.8.1 release notes

[English](RELEASE-NOTES.md) | [简体中文](RELEASE-NOTES.zh-CN.md)

## What this release is

`v0.8.1` (released on 2026-12-01) fixes the held-changes dialog (single-row decisions, whole-scope approval) and the Web UI refresh retry on the server, and adds `push-del`, `push-test`, `versions` and `ls` to the admin status tool. For the full overview of kaze-sync's features, see the [user manual](docs/manuals/user-manual.md), the [changelog](CHANGELOG.md), or the `v0.1.0` release notes in the Git tag `v0.1.0`. The prebuilt packages and installers (`kaze-sync-0.8.1-linux-amd64.tar.gz`, `kaze-sync-0.8.1-windows-amd64.zip`, `kaze-sync-server-0.8.1-linux-amd64.sh`, `kaze-sync-client-0.8.1-linux-amd64.sh`, `kaze-sync-client-0.8.1-windows-amd64-setup.exe`, `SHA256SUMS`, x86-64 only) are on the [GitHub Releases](https://github.com/pellorao/kaze-sync/releases) page; check them with `sha256sum -c SHA256SUMS` ([user manual, section 2.1](docs/manuals/user-manual.md#21-install-with-the-server-installer)). Identify a build with `kaze-syncd --version` and `kaze-syncc --version` and by the Git tag `v0.8.1`. The Windows installer is not code-signed: SmartScreen shows a warning, see the user manual.

## Highlights

- Fix: a single-row decision in the held-changes dialog is no longer rejected by the whole-scope digest, and a whole-scope approval is bound to what it showed (needs the new server); a failed refresh of the newest Web UI data retries up to three times. Details in the [changelog](CHANGELOG.md).
- New: `tools/adminstatus` verbs `push-del`, `push-test`, `versions` and `ls`.

## Upgrading

The protocol, the minimum client version and the database schemas are unchanged, and the client code is unchanged since v0.8.0. The fixes take effect on the new server, so upgrade the server first (run the new server installer as root, or `./kaze-syncd install --data <same directory>` with the new binary (add `--wan` if you used it before on OpenWrt), [user manual, section 15](docs/manuals/user-manual.md#15-upgrading)); upgrading the clients is optional.

## Known limitations

The known limitations are unchanged from [v0.4.0](CHANGELOG.md): root-only server installation, x86-64 prebuilt packages only, no auto-update (an upgrade runs only when you start it), the scope boundaries in [manual section 18](docs/manuals/user-manual.md#18-what-kaze-sync-does-not-do), not a backup, Windows symbolic links need Developer Mode, high-frequency files create many versions, and a server rollback after a database migration needs the pre-upgrade backup.
