# Deep test runs

Read at the end of each milestone, before a release, and at each weekly test cleanup: run each deep run below once at these times. Day-to-day test rules are in `docs/agents/development.md`.

## Simulation and crash points

The default `go test` runs the simulation and the crash-point scan at reduced scale (16 seeds x 60 steps; crash points: 1 script x 8 steps). The design requires the full scale (1000 seeds, several hundred steps), which runs as a deep run:

```
SIM_SEEDS=1000 SIM_STEPS=300 SIM_SCRIPTS=5 SIM_CRASH_STEPS=70 go test ./internal/client -count=1
```

It takes about 2800 CPU seconds; do not run it at the same time as other tests.

## Bounded model check of the single-writer scope

`TestModelCheckSingleWriter` (`internal/client/sim_mc_test.go`; 2 devices x 1 single-writer scope; a crash once before and once after each HTTP request of each script) defaults to 1 step per device (54 scripts, under 1 second). The deep runs are:

- `MC_STEPS=2`: 1834 scripts.
- `MC_STEPS=3`: about 155,000 scripts. One process exceeds the default 10-minute `go test` timeout, so add `-timeout`, or split the work over n processes in parallel with `MC_SHARD=i/n`. A process uses 4 workers (fixed); more only compete for the SQLite lock.

At 4 steps per device there are about 15 million scripts, which cannot be run to completion on the real code.

## Memory and duration figures

These were measured at full scale, before the default was reduced. Before the fix, the single-process RSS peak was about 10.3 GB for `TestCrashAtEveryCall` in `internal/client` and about 4.5 GB for `TestSimulation` (1000 seeds); the cause is described under "Test conventions" in `docs/agents/development.md` (`cleanupOnce`). With `cleanupOnce` the peaks are about 0.40 GB and 0.37 GB, and the durations are unchanged: about 1 min 50 s and 1 min 6 s on 32 threads.
