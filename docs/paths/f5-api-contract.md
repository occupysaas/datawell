# F5: API contract and mock server

Issue: [#5](https://github.com/occupysaas/datawell/issues/5)

- **Area:** Foundation
- **Size:** Large
- **Needs:** [F2](f2-interviews.md), [F3](f3-skeleton-from-gidora.md), [F4](f4-local-stack.md)
- **For 0.1.0:** yes
- **Unblocks:** [A1](a1-roles-access.md)

## Scope

If this seems to need more, raise it on the issue rather than widening the item.

- Take catalog operations from Unity Catalog's Apache-2.0 `api/all.yaml`.
- For jobs, workspace, compute and SQL, derive paths and types from the Apache-2.0 `databricks-sdk-go` with a script, because it holds no API description file.
- Record the source of each operation and keep the notices.
- Generated Go and TypeScript types, and a mock server.

## Out of scope

- Working endpoints.

## Code areas

- `api/`
- `internal/api`
- `web/src/api`
- NOTICE

## Decisions needed

- Which operations are in 0.1.0.
- How a script reads the SDK without breaking at every release.

## How to start

1. Claim the issue (see [Claiming](README.md#claiming)).
2. Spec: run `superpowers:brainstorming` and settle the decisions above in `docs/superpowers/specs/YYYY-MM-DD-f5-api-contract-design.md`.
3. Plan: run `superpowers:writing-plans` on the approved spec and save `docs/superpowers/plans/YYYY-MM-DD-f5-api-contract.md`.
4. Build it as [Working with agents](../agents.md) describes.
5. Branch: `f5-api-contract`. The pull request says `Closes #5`.
