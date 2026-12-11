---
type: reference
links:
  - rel: part-of
    to: CLAUDE.md
    note: CLAUDE.md links here for deferred work
---

# Mycelium — deferred follow-ups

Known, intentionally-deferred work. Each item is a conscious deferral, not an oversight — recorded here so it isn't lost. Remove an item when it's done.

## A vanished component is reported on one audit only

`myco audit --dir` compares the graph with `previous.json` and then overwrites it, so a repo that drops out of the graph (deleted, renamed, no longer scanned) is a staleness finding on the next audit and never again. An audit that reads a hub has no baseline at all. Today the only scheduled audit is `fleet.sh`'s, on a local `--dir`, so a vanished repo shows once in its grid and then disappears.

Unlock: decide how long a vanished component stays reported (until its id is listed in the overlay's `ignore`, or for a fixed time), then keep the baseline where every audit reads it: beside `graph.json`, served by the hub for a hub-read audit.
