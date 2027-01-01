# DataWell roadmap

This page splits DataWell into items that several people and their agents can build at once. Each has a one-page brief here and an issue labelled `path`. The design behind it is [the roadmap design](../superpowers/specs/2026-12-29-datawell-roadmap-design.md).

**Only the "Needs" column decides the order.** An item can be claimed when everything it needs has merged. GitHub shows the same on each issue as "Blocked by".

Ideas that aren't planned yet are on [the voting page](../voting.md).

## The first preview

`0.1.0-rc.1` comes before the rest of 0.1.0, so that people can try something real: **browse tables and run SQL on made-up data.** It needs [C1](c1-catalog-api.md), [C2](c2-grants.md), [K2](k2-limits-idle.md), [Q1](q1-sql-statements.md), [C3](c3-data-explorer.md) and [Q2](q2-sql-editor.md), so these go first. A notebooks page without running comes early too, as the first part of [B3](b3-notebook-editor.md).

- **It is only for made-up data and people you trust.** Its release text, the README and the install guide say so.
- **K2 doesn't wait for the break-out attempt** on [K1's issue](https://github.com/occupysaas/datawell/issues/9). That attempt and the [security review](l2-security-review.md) still come before 0.1.0.

## Free on day one

- [F1](f1-source-policy.md) Source policy and project rules (maintainer-only)

Merging F1 frees [F3](f3-skeleton-from-gidora.md) (Server and app skeleton from Gidora), [F4](f4-local-stack.md) (Spark, Unity Catalog and storage together) and [P3](p3-compare-tool.md) (Compare with a free Databricks account).

The live status is always the issue list:

```bash
gh issue list -R occupysaas/datawell --label path --state open --limit 100
```

## Items

### Foundation

| Item | Size | Needs | 0.1.0 | Issue |
|---|---|---|---|---|
| [F1 Source policy and project rules](f1-source-policy.md) (maintainer-only) | Small | nothing | yes | [#1](https://github.com/occupysaas/datawell/issues/1) |
| [F3 Server and app skeleton from Gidora](f3-skeleton-from-gidora.md) | Large | F1 | yes | [#3](https://github.com/occupysaas/datawell/issues/3) |
| [F4 Spark, Unity Catalog and storage together](f4-local-stack.md) | Large | F1 | yes | [#4](https://github.com/occupysaas/datawell/issues/4) |
| [F5 API contract and mock server](f5-api-contract.md) | Large | F3, F4 | yes | [#5](https://github.com/occupysaas/datawell/issues/5) |

### Access

| Item | Size | Needs | 0.1.0 | Issue |
|---|---|---|---|---|
| [A1 Roles and access](a1-roles-access.md) | Large | F5 | yes | [#6](https://github.com/occupysaas/datawell/issues/6) |
| [A2 Secrets](a2-secrets.md) | Medium | A1, K1 | yes | [#7](https://github.com/occupysaas/datawell/issues/7) |
| [A3 Log of access and runs](a3-audit-log.md) | Medium | A1, Q1 | yes | [#8](https://github.com/occupysaas/datawell/issues/8) |

### Compute

| Item | Size | Needs | 0.1.0 | Issue |
|---|---|---|---|---|
| [K1 Run code in isolation](k1-isolated-runner.md) | Large | A1, F4 | yes | [#9](https://github.com/occupysaas/datawell/issues/9) |
| [K2 Limits and stopping when idle](k2-limits-idle.md) | Medium | K1 | yes | [#10](https://github.com/occupysaas/datawell/issues/10) |
| [K3 Python libraries](k3-libraries.md) | Medium | K1 | yes | [#11](https://github.com/occupysaas/datawell/issues/11) |
| [K4 Run on Kubernetes](k4-kubernetes.md) | Large | K2 | later | [#12](https://github.com/occupysaas/datawell/issues/12) |

### Catalog

| Item | Size | Needs | 0.1.0 | Issue |
|---|---|---|---|---|
| [C1 Catalogs, schemas and tables](c1-catalog-api.md) | Large | A1, F4 | yes | [#13](https://github.com/occupysaas/datawell/issues/13) |
| [C2 Table permissions](c2-grants.md) | Large | C1, K1 | yes | [#14](https://github.com/occupysaas/datawell/issues/14) |
| [C3 Browse data](c3-data-explorer.md) | Medium | C2 | yes | [#15](https://github.com/occupysaas/datawell/issues/15) |
| [C4 Files into tables](c4-upload-files.md) | Medium | C2 | later | [#16](https://github.com/occupysaas/datawell/issues/16) |
| [C5 Rules by row and column](c5-row-column-rules.md) | Large | C2 | later | [#17](https://github.com/occupysaas/datawell/issues/17) |

### SQL

| Item | Size | Needs | 0.1.0 | Issue |
|---|---|---|---|---|
| [Q1 Run SQL](q1-sql-statements.md) | Large | C2, K2 | yes | [#18](https://github.com/occupysaas/datawell/issues/18) |
| [Q2 SQL editor](q2-sql-editor.md) | Large | Q1, C3 | yes | [#19](https://github.com/occupysaas/datawell/issues/19) |
| [Q3 Dashboards](q3-dashboards.md) | Large | Q2 | later | [#20](https://github.com/occupysaas/datawell/issues/20) |

### Notebooks

| Item | Size | Needs | 0.1.0 | Issue |
|---|---|---|---|---|
| [B1 Folders and notebooks](b1-workspace-notebooks.md) | Large | A1 | yes | [#21](https://github.com/occupysaas/datawell/issues/21) |
| [B2 Run notebooks](b2-run-notebooks.md) | Large | B1, K3, C2 | yes | [#22](https://github.com/occupysaas/datawell/issues/22) |
| [B3 Notebook editor](b3-notebook-editor.md) | Large | B2 | yes | [#23](https://github.com/occupysaas/datawell/issues/23) |
| [B4 Notebook helpers](b4-notebook-helpers.md) | Medium | B2, A2 | yes | [#24](https://github.com/occupysaas/datawell/issues/24) |
| [B5 Notebooks in Git](b5-git-folders.md) | Medium | B1, A2 | later | [#25](https://github.com/occupysaas/datawell/issues/25) |

### Jobs

See [Jobs and runs](../jobs.md) for the J1 API. Schedules and pages follow in J2 and J3.

| Item | Size | Needs | 0.1.0 | Issue |
|---|---|---|---|---|
| [J1 Jobs and runs](j1-jobs-runs.md) | Large | B2 | yes | [#26](https://github.com/occupysaas/datawell/issues/26) |
| [J2 Schedules and alerts](j2-schedules.md) | Medium | J1, N1 | yes | [#27](https://github.com/occupysaas/datawell/issues/27) |
| [J3 Job pages](j3-jobs-pages.md) | Medium | J1 | yes | [#28](https://github.com/occupysaas/datawell/issues/28) |
| [N1 Notifications](n1-notifications.md) | Small | A1 | yes | [#29](https://github.com/occupysaas/datawell/issues/29) |

### Machine learning

| Item | Size | Needs | 0.1.0 | Issue |
|---|---|---|---|---|
| [M1 Experiments and models with MLflow](m1-mlflow.md) | Medium | B2 | later | [#30](https://github.com/occupysaas/datawell/issues/30) |
| [M2 Serve a model](m2-model-serving.md) | Large | M1, K2 | later | [#31](https://github.com/occupysaas/datawell/issues/31) |

### Suite

| Item | Size | Needs | 0.1.0 | Issue |
|---|---|---|---|---|
| [S1 Data from the other nine products](s1-suite-data.md) | Large | S3, C4 | later | [#32](https://github.com/occupysaas/datawell/issues/32) |
| [S2 Sign in with Zeroauthy, alerts in Whisperwell](s2-suite-sign-in-alerts.md) | Medium | J2 | yes | [#64](https://github.com/occupysaas/datawell/issues/64) |
| [S3 Daily copy from PostgreSQL](s3-postgresql-copy.md) | Large | J2, A2 | yes | [#99](https://github.com/occupysaas/datawell/issues/99) |

### Moving from Databricks

| Item | Size | Needs | 0.1.0 | Issue |
|---|---|---|---|---|
| [I1 Import notebooks, queries and jobs](i1-import-workspace.md) | Large | J1, Q2 | yes | [#33](https://github.com/occupysaas/datawell/issues/33) |
| [I2 Copy tables](i2-import-tables.md) | Large | C2, J1 | yes | [#34](https://github.com/occupysaas/datawell/issues/34) |
| [I3 Try a real move, and a guide](i3-real-import-check.md) (maintainer-only) | Medium | I1, I2, J2 | yes | [#35](https://github.com/occupysaas/datawell/issues/35) |

### Compatible API

| Item | Size | Needs | 0.1.0 | Issue |
|---|---|---|---|---|
| [P1 Check with Databricks' own libraries](p1-client-checks.md) | Medium | J1, Q1, B1 | yes | [#36](https://github.com/occupysaas/datawell/issues/36) |
| [P2 The rest of the API](p2-rest-of-api.md) | Large | P1 | later | [#37](https://github.com/occupysaas/datawell/issues/37) |
| [P3 Compare with a free Databricks account](p3-compare-tool.md) | Medium | F1 | yes | [#58](https://github.com/occupysaas/datawell/issues/58) |

### Release

| Item | Size | Needs | 0.1.0 | Issue |
|---|---|---|---|---|
| [L1 Release pipeline](l1-release-pipeline.md) | Medium | F3 | yes | [#38](https://github.com/occupysaas/datawell/issues/38) |
| [L2 Security review](l2-security-review.md) (maintainer-only) | Large | I3, P1, J3, B3, B4, A3, S3 | yes | [#39](https://github.com/occupysaas/datawell/issues/39) |
| [L3 Release 0.1.0](l3-release-0-1-0.md) (maintainer-only) | Medium | L1, L2, S2 | yes | [#40](https://github.com/occupysaas/datawell/issues/40) |

## Claiming

- **Claim:** comment `claiming` on the issue. The maintainer confirms by adding `claimed` and assigning you.
- **First comment wins** until the maintainer confirms or declines it.
- **Release:** comment `released` if you stop, and say where the work stands.
- **Finish:** the pull request says `Closes #<issue>`.

## Free items

An item is free when its issue is open, it has no `claimed` label and no waiting `claiming` comment, everything it needs has merged, and it isn't `maintainer-only` (unless you are the maintainer).

## Shared files

Two free items can still touch the same file. The ones to watch are the API contract, the database migrations, the language files and the route list.

- Change them in the smallest commit you can, and merge from `main` before opening the pull request.
- A migration takes its number when its branch merges: the next one after the latest on `main`. Never edit one that has merged.
