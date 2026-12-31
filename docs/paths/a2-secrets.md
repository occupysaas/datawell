# A2: Secrets

Issue: [#7](https://github.com/occupysaas/datawell/issues/7)

- **Area:** Access
- **Size:** Medium
- **Needs:** [A1](a1-roles-access.md), [K1](k1-isolated-runner.md)
- **For 0.1.0:** yes
- **Unblocks:** [B4](b4-notebook-helpers.md), [B5](b5-git-folders.md), [S3](s3-postgresql-copy.md)

## Scope

If this seems to need more, raise it on the issue rather than widening the item.

- Store passwords and keys encrypted, use them in notebooks and jobs, and hide them in output.

## Out of scope

- Outside secret stores.

## Code areas

- `internal/secrets`

## Decisions needed

- What hiding can't prevent, said plainly in the guide.

## How to start

1. Claim the issue (see [Claiming](README.md#claiming)).
2. Spec: run `superpowers:brainstorming` and settle the decisions above in `docs/superpowers/specs/YYYY-MM-DD-a2-secrets-design.md`.
3. Plan: run `superpowers:writing-plans` on the approved spec and save `docs/superpowers/plans/YYYY-MM-DD-a2-secrets.md`.
4. Build it as [Working with agents](../agents.md) describes.
5. Branch: `a2-secrets`. The pull request says `Closes #7`.
