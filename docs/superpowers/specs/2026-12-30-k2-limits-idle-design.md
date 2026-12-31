# K2: Limits, a queue, and stopping when idle

Status: approved by the maintainer in conversation (2026-12-30). This page is both spec and plan. Item: [K2](../../paths/k2-limits-idle.md).

## Intent

A small server has room for a few environments. Forgotten ones must not keep others out, and someone who comes when it is full should wait their turn and not get an error.

[K1](2026-12-30-k1-isolated-runner-design.md) already limits the memory, processors, processes and temporary files of each environment.

## Approaches

How DataWell knows that an environment is idle:

1. **DataWell notes when it is used (picked).** Every query and cell goes through the server, so it knows when one runs. Nothing inside the environment has to be believed.
2. **Watching the connection.** A long query can be silent for hours, and an open connection may do nothing.
3. **Asking Spark.** People's code runs beside it and could answer anything.

## Decisions

### Stopping when idle

- **Idle** means that no query or cell runs, and the last one ended, or the environment started, that long ago.
- **After 60 minutes by default.** `autotermination_minutes` changes it for one cluster, from 10 to 43,200 (30 days), as the client library says. `0` means never.
- **This differs from Databricks:** its client library says that a cluster without this field never stops. Here it stops after the default, because one forgotten cluster can fill a small server. The answer names the real number, and `docs/compat/decisions.md` says so. `DATAWELL_IDLE_MINUTES` changes the default, and `0` there gives Databricks' behavior.
- **What is lost:** variables and temporary tables. Notebooks, tables and saved results stay. The state says that it stopped because nobody used it.

### When the server is full

- **Whoever starts one waits in a queue,** first come, first served. The cluster is `PENDING`, and its message says that it waits for room.
- **While someone waits, an environment that was idle for 10 minutes makes room,** the one that was idle longest first. One set to `0` is never stopped for that.
- **After 30 minutes the wait ends** with a message that says so. Stopping or deleting the cluster ends it too, and so does turning off its person's account.
- **Full** means the number of environments (`DATAWELL_RUNNER_MAX`), or their memory together. The runner allows three quarters of the machine's memory. `DATAWELL_RUNNER_MEMORY` changes that. A size that could never fit is refused at once.
- **A small one never overtakes a large one** that came earlier, or the large one might wait forever. Only a cluster that had room and starts again goes first.
- **Who starts one and is first in the queue hears at once if it fails.** For the others it is tried again.
- **The queue is in PostgreSQL,** so it survives a restart, and several servers share it.

### Time

- **One query or cell may run for 24 hours.** `DATAWELL_MAX_RUN_HOURS` changes it. Q1 and B2 stop what takes longer. This item gives them the limit and tests it with a pretend query.
- **If the database can't be reached for 5 minutes, a query ends.** Otherwise another server could take its environment for idle.
- **An environment that is used has no limit on its age.**

## For Q1 and B2

One function says that a cluster is used, and gives back another one to call at the end. In between it renews its mark every minute. If the server stops in the middle, the mark gets old, and the environment counts as idle from then on.

## Not in this item

Pages for this (Q2 and B3 show the state), automatic scaling, limits for each person, and starting a stopped cluster by itself when a query comes (Q1).

## Steps

1. The runner counts memory, and refuses what can never fit.
2. A migration: when a cluster was last used, its idle time, and since when it waits.
3. Marking use, and stopping idle environments.
4. The queue, and making room while someone waits.
5. `autotermination_minutes` and the reasons in the compatible API, `docs/running-code.md`, `docs/compat/` and the changelog.

## Tests that must exist

- A cluster in use is never stopped, also when the query is silent, when it starts just as the idle time ends, and with two servers.
- A server that stops in the middle doesn't keep an environment alive forever.
- The queue keeps its order over a restart. Two servers never start the same cluster twice or go over the limit.
- Whoever loses their account or their right to the cluster while they wait doesn't get it.
- Tests set the times in the database. None waits for real, and none measures speed.
- In the isolation check: with room for two, a third waits, and starts when one stops.
