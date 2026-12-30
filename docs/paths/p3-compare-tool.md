# P3: Compare with a free Databricks account

Issue: [#58](https://github.com/occupysaas/datawell/issues/58)

- **Area:** Compatible API
- **Size:** Medium
- **Needs:** [F1](f1-source-policy.md)
- **For 0.1.0:** yes
- **Unblocks:** nothing directly. Every item about compatibility can use it.

## Scope

If this seems to need more, raise it on the issue rather than widening the item.

- A small command-line tool of our own, built on the Apache-2.0 `databricks-sdk-py` or `databricks-sdk-go`.
- It runs a list of cases with made-up data against a free Databricks account, and writes down status codes, fields, types and defaults.
- It runs the same cases against DataWell and lists the differences. Until DataWell has endpoints, the first half is useful alone.
- It calls only documented public operations, slowly, and deletes what it made.
- It removes tokens, workspace addresses, account details and personal data before writing anything to disk.

## Out of scope

- The Databricks command-line tool. Its licence allows use only with Databricks' own services, so it can't be pointed at DataWell.
- Running against Databricks in GitHub Actions. That would need someone's credentials.
- Load tests.

## Code areas

- `compat/`
- `docs/compat`

## Decisions needed

- Python or Go.
- How cases are written, so that adding one takes a few lines.
- Which operations a free account offers.

## How to start

1. Claim the issue (see [Claiming](README.md#claiming)).
2. Spec: run `superpowers:brainstorming` and settle the decisions above in `docs/superpowers/specs/YYYY-MM-DD-p3-compare-tool-design.md`.
3. Plan: run `superpowers:writing-plans` on the approved spec and save `docs/superpowers/plans/YYYY-MM-DD-p3-compare-tool.md`.
4. Build it as [Working with agents](../agents.md) describes.
5. Branch: `p3-compare-tool`. The pull request says `Closes #58`.
