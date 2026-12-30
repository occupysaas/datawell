# F2: Talk to small data teams

Issue: [#2](https://github.com/occupysaas/datawell/issues/2)

- **Area:** Foundation
- **Size:** Small
- **Needs:** nothing
- **For 0.1.0:** yes
- **Notes:** maintainer-only
- **Unblocks:** [F5](f5-api-contract.md)

## Scope

If this seems to need more, raise it on the issue rather than widening the item.

- Three to five talks with teams that pay for Databricks and have less than about ten terabytes: what they run, what it costs, and what they never use.
- Decide whether to go on. This is the product with the least proof of demand.

## Out of scope

- Sales.

## Code areas

- `docs/research`

## Decisions needed

- Whether to continue, and what 0.1.0 must have.

## How to start

1. Claim the issue (see [Claiming](README.md#claiming)).
2. Spec: run `superpowers:brainstorming` and settle the decisions above in `docs/superpowers/specs/YYYY-MM-DD-f2-interviews-design.md`.
3. Plan: run `superpowers:writing-plans` on the approved spec and save `docs/superpowers/plans/YYYY-MM-DD-f2-interviews.md`.
4. Build it as [Working with agents](../agents.md) describes.
5. Branch: `f2-interviews`. The pull request says `Closes #2`.
