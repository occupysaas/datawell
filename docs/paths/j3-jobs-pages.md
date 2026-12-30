# J3: Job pages

Issue: [#28](https://github.com/occupysaas/datawell/issues/28)

- **Area:** Jobs
- **Size:** Medium
- **Needs:** [J1](j1-jobs-runs.md)
- **For 0.1.0:** yes
- **Unblocks:** [L2](l2-security-review.md)

## Scope

If this seems to need more, raise it on the issue rather than widening the item.

- Create and edit jobs, see the tasks as a graph, and find why a run failed.

## Out of scope

- Cost reports.

## Code areas

- `web/src/jobs`

## Decisions needed

- How long runs are kept.

## How to start

1. Claim the issue (see [Claiming](README.md#claiming)).
2. Spec: run `superpowers:brainstorming` and settle the decisions above in `docs/superpowers/specs/YYYY-MM-DD-j3-jobs-pages-design.md`.
3. Plan: run `superpowers:writing-plans` on the approved spec and save `docs/superpowers/plans/YYYY-MM-DD-j3-jobs-pages.md`.
4. Build it as [Working with agents](../agents.md) describes.
5. Branch: `j3-jobs-pages`. The pull request says `Closes #28`.
