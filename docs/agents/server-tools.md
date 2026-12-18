# Tools that act on a live server

Read before running `go run ./tools/adminstatus` or the e2e write-control drill (`go run ./e2e -wc ...`) against a running server. The commands and flags are described in `docs/operations.md`.

## `tools/adminstatus`

- Every command that writes (`-rename`, `-resolve -yes`, `-rules -apply`, and every write verb with `-yes`) changes the live state. Run it only after the maintainer has approved that operation. `-rename OLD=NEW` commits at once, with no dry run.
- `-resolve` decides the user's data; `-rules -apply` changes the live sync configuration and deletes server-side files.
- Before removing exclusion rules, read the `files that sync again: N file(s)` count of the dry run; if it is large, ask the maintainer first.
- A registration code from `device-add` (valid for 15 minutes) is as sensitive as the password: hand it only to the device it is for.

## e2e write-control drill (`-wc`)

- Give the administrator password only through the environment variable `KAZE_E2E_PASSWORD`, never on the command line, where it would enter the shell history.
- Do not restart the server in the middle of a drill.
