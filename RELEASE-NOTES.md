# kaze-sync v0.8.0 release notes

[English](RELEASE-NOTES.md) | [简体中文](RELEASE-NOTES.zh-CN.md)

## What this release is

`v0.8.0` (released on 2026-11-30) lets the admin status tool decide held changes, edit exclusion rules and run the Web-only operations, binds the held-changes dialog to a snapshot of what it shows so a folded row cannot hide a later change, and fixes discarding and the `since` of unsent changes on the client. For the full overview of kaze-sync's features, see the [user manual](docs/manuals/user-manual.md), the [changelog](CHANGELOG.md), or the `v0.1.0` release notes in the Git tag `v0.1.0`. The prebuilt packages and installers (`kaze-sync-0.8.0-linux-amd64.tar.gz`, `kaze-sync-0.8.0-windows-amd64.zip`, `kaze-sync-server-0.8.0-linux-amd64.sh`, `kaze-sync-client-0.8.0-linux-amd64.sh`, `kaze-sync-client-0.8.0-windows-amd64-setup.exe`, `SHA256SUMS`, x86-64 only) are on the [GitHub Releases](https://github.com/pellorao/kaze-sync/releases) page; check them with `sha256sum -c SHA256SUMS` ([user manual, section 2.1](docs/manuals/user-manual.md#21-download-and-verify-the-server-package)). Identify a build with `kaze-syncd --version` and `kaze-syncc --version` and by the Git tag `v0.8.0`. The Windows installer is not code-signed: SmartScreen shows a warning, see the user manual.

## Highlights

- New: `tools/adminstatus` has `-resolve` (decide held changes, a dry run unless `-yes -approve ID`), `-rules` (append exclusion rules, saved only with `-apply`) and verbs for the Web-only operations (a dry run unless `-yes`).
- Fix: a whole-scope or folded-directory decision in the held-changes dialog is bound to a digest of the held changes it showed (needs the new server); discard keeps a file that was saved during its server probe; the `since` of later changes no longer runs ahead of unsent files; an older page refresh cannot overwrite a newer one. Client, server and Web UI; details in the [changelog](CHANGELOG.md).

## Upgrading

The protocol (only the Web form of the held-changes dialog gets a new field, so older servers and clients still work), the minimum client version and the database schemas are unchanged. The snapshot binding of the held-changes dialog takes effect only on the new server, and `adminstatus -resolve -yes` on a folded range needs it. Upgrade the server first (run the new server installer as root, or `./kaze-syncd install` with the new binary, [user manual, section 15](docs/manuals/user-manual.md#15-upgrading)), then the clients.

## Known limitations

The known limitations are unchanged from [v0.4.0](CHANGELOG.md): root-only server installation, x86-64 prebuilt packages only, no auto-update (an upgrade runs only when you start it), the scope boundaries in [manual section 18](docs/manuals/user-manual.md#18-what-kaze-sync-does-not-do), not a backup, Windows symbolic links need Developer Mode, high-frequency files create many versions, and a server rollback after a database migration needs the pre-upgrade backup.
