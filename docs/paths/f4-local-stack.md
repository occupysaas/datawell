# F4: Spark, Unity Catalog and storage together

Issue: [#4](https://github.com/occupysaas/datawell/issues/4)

- **Area:** Foundation
- **Size:** Large
- **Needs:** [F1](f1-source-policy.md)
- **For 0.1.0:** yes
- **Unblocks:** [F5](f5-api-contract.md), [K1](k1-isolated-runner.md), [C1](c1-catalog-api.md)

## Scope

If this seems to need more, raise it on the issue rather than widening the item.

- A Docker Compose file that runs Apache Spark with Spark Connect, open-source Unity Catalog, Delta Lake and S3-compatible storage, all Apache-2.0 or similar.
- A script that makes a table, reads it back, and proves that access rules hold.
- Record versions that work together.

## Out of scope

- Our own server.

## Code areas

- `deploy/`
- `docs/engines.md`

## Decisions needed

- Which storage server, given its licence.
- Whether Unity Catalog's open version enforces enough by itself.

## How to start

1. Claim the issue (see [Claiming](README.md#claiming)).
2. Spec: run `superpowers:brainstorming` and settle the decisions above in `docs/superpowers/specs/YYYY-MM-DD-f4-local-stack-design.md`.
3. Plan: run `superpowers:writing-plans` on the approved spec and save `docs/superpowers/plans/YYYY-MM-DD-f4-local-stack.md`.
4. Build it as [Working with agents](../agents.md) describes.
5. Branch: `f4-local-stack`. The pull request says `Closes #4`.
