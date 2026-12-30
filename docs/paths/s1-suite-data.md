# S1: Data from the rest of the suite

Issue: [#32](https://github.com/occupysaas/datawell/issues/32)

- **Area:** Suite
- **Size:** Large
- **Needs:** [J2](j2-schedules.md), [C4](c4-upload-files.md)
- **For 0.1.0:** no

## Scope

If this seems to need more, raise it on the issue rather than widening the item.

- Copy Gidora, SalesCompel, Servidora and Greetwell data into tables on a schedule, through their APIs.
- SereneHR only with an administrator's choice of fields, never pay or medical data by default.

## Out of scope

- Reading their databases directly.

## Code areas

- `connectors/`

## Decisions needed

- How access in the source is kept in the tables.

## How to start

1. Claim the issue (see [Claiming](README.md#claiming)).
2. Spec: run `superpowers:brainstorming` and settle the decisions above in `docs/superpowers/specs/YYYY-MM-DD-s1-suite-data-design.md`.
3. Plan: run `superpowers:writing-plans` on the approved spec and save `docs/superpowers/plans/YYYY-MM-DD-s1-suite-data.md`.
4. Build it as [Working with agents](../agents.md) describes.
5. Branch: `s1-suite-data`. The pull request says `Closes #32`.
