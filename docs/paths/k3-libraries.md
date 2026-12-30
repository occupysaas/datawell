# K3: Python libraries

Issue: [#11](https://github.com/occupysaas/datawell/issues/11)

- **Area:** Compute
- **Size:** Medium
- **Needs:** [K1](k1-isolated-runner.md)
- **For 0.1.0:** yes
- **Unblocks:** [B2](b2-run-notebooks.md)

## Scope

If this seems to need more, raise it on the issue rather than widening the item.

- Install listed packages for a notebook or job, from a mirror if the company has one, the same way every time.

## Out of scope

- Building system packages.

## Code areas

- `internal/runner`

## Decisions needed

- How packages are cached.

## How to start

1. Claim the issue (see [Claiming](README.md#claiming)).
2. Spec: run `superpowers:brainstorming` and settle the decisions above in `docs/superpowers/specs/YYYY-MM-DD-k3-libraries-design.md`.
3. Plan: run `superpowers:writing-plans` on the approved spec and save `docs/superpowers/plans/YYYY-MM-DD-k3-libraries.md`.
4. Build it as [Working with agents](../agents.md) describes.
5. Branch: `k3-libraries`. The pull request says `Closes #11`.
