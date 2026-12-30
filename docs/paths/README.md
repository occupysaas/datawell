# DataWell roadmap

This page splits DataWell into items that several people and their agents can build at once. Each has a one-page brief here and an issue labelled `path`. The design behind it is [the roadmap design](../superpowers/specs/2026-12-29-datawell-roadmap-design.md).

**Only the "Needs" column decides the order.** An item can be claimed when everything it needs has merged. GitHub shows the same on each issue as "Blocked by".

## Free on day one

- [F1](f1-source-policy.md) Source policy and project rules (maintainer-only)
- [F2](f2-interviews.md) Talk to small data teams (maintainer-only)

Merging F1 frees [F3](f3-skeleton-from-gidora.md) (Server and app skeleton from Gidora) and [F4](f4-local-stack.md) (Spark, Unity Catalog and storage together).

The live status is always the issue list:

```bash
gh issue list -R occupysaas/datawell --label path --state open --limit 100
```

## Items

### Foundation

| Item | Size | Needs | 0.1.0 | Issue |
|---|---|---|---|---|
| [F1 Source policy and project rules](f1-source-policy.md) (maintainer-only) | Small | nothing | yes | {{issue:F1}} |
| [F2 Talk to small data teams](f2-interviews.md) (maintainer-only) | Small | nothing | yes | {{issue:F2}} |
| [F3 Server and app skeleton from Gidora](f3-skeleton-from-gidora.md) | Large | F1 | yes | {{issue:F3}} |
| [F4 Spark, Unity Catalog and storage together](f4-local-stack.md) | Large | F1 | yes | {{issue:F4}} |
| [F5 API contract and mock server](f5-api-contract.md) | Large | F2, F3, F4 | yes | {{issue:F5}} |

### Access

| Item | Size | Needs | 0.1.0 | Issue |
|---|---|---|---|---|
| [A1 Roles and access](a1-roles-access.md) | Large | F5 | yes | {{issue:A1}} |
| [A2 Secrets](a2-secrets.md) | Medium | A1, K1 | yes | {{issue:A2}} |
| [A3 Log of access and runs](a3-audit-log.md) | Medium | A1, Q1 | yes | {{issue:A3}} |

### Compute

| Item | Size | Needs | 0.1.0 | Issue |
|---|---|---|---|---|
| [K1 Run code in isolation](k1-isolated-runner.md) | Large | A1, F4 | yes | {{issue:K1}} |
| [K2 Limits and stopping when idle](k2-limits-idle.md) | Medium | K1 | yes | {{issue:K2}} |
| [K3 Python libraries](k3-libraries.md) | Medium | K1 | yes | {{issue:K3}} |
| [K4 Run on Kubernetes](k4-kubernetes.md) | Large | K2 | later | {{issue:K4}} |

### Catalog

| Item | Size | Needs | 0.1.0 | Issue |
|---|---|---|---|---|
| [C1 Catalogs, schemas and tables](c1-catalog-api.md) | Large | A1, F4 | yes | {{issue:C1}} |
| [C2 Table permissions](c2-grants.md) | Large | C1, K1 | yes | {{issue:C2}} |
| [C3 Browse data](c3-data-explorer.md) | Medium | C2 | yes | {{issue:C3}} |
| [C4 Files into tables](c4-upload-files.md) | Medium | C2 | later | {{issue:C4}} |
| [C5 Rules by row and column](c5-row-column-rules.md) | Large | C2 | later | {{issue:C5}} |

### SQL

| Item | Size | Needs | 0.1.0 | Issue |
|---|---|---|---|---|
| [Q1 Run SQL](q1-sql-statements.md) | Large | C2, K2 | yes | {{issue:Q1}} |
| [Q2 SQL editor](q2-sql-editor.md) | Large | Q1, C3 | yes | {{issue:Q2}} |
| [Q3 Dashboards](q3-dashboards.md) | Large | Q2 | later | {{issue:Q3}} |

### Notebooks

| Item | Size | Needs | 0.1.0 | Issue |
|---|---|---|---|---|
| [B1 Folders and notebooks](b1-workspace-notebooks.md) | Large | A1 | yes | {{issue:B1}} |
| [B2 Run notebooks](b2-run-notebooks.md) | Large | B1, K3, C2 | yes | {{issue:B2}} |
| [B3 Notebook editor](b3-notebook-editor.md) | Large | B2 | yes | {{issue:B3}} |
| [B4 Notebook helpers](b4-notebook-helpers.md) | Medium | B2, A2 | yes | {{issue:B4}} |
| [B5 Notebooks in Git](b5-git-folders.md) | Medium | B1, A2 | later | {{issue:B5}} |

### Jobs

| Item | Size | Needs | 0.1.0 | Issue |
|---|---|---|---|---|
| [J1 Jobs and runs](j1-jobs-runs.md) | Large | B2 | yes | {{issue:J1}} |
| [J2 Schedules and alerts](j2-schedules.md) | Medium | J1, N1 | yes | {{issue:J2}} |
| [J3 Job pages](j3-jobs-pages.md) | Medium | J1 | yes | {{issue:J3}} |
| [N1 Notifications](n1-notifications.md) | Small | A1 | yes | {{issue:N1}} |

### Machine learning

| Item | Size | Needs | 0.1.0 | Issue |
|---|---|---|---|---|
| [M1 Experiments and models with MLflow](m1-mlflow.md) | Medium | B2 | later | {{issue:M1}} |
| [M2 Serve a model](m2-model-serving.md) | Large | M1, K2 | later | {{issue:M2}} |

### Suite

| Item | Size | Needs | 0.1.0 | Issue |
|---|---|---|---|---|
| [S1 Data from the rest of the suite](s1-suite-data.md) | Large | J2, C4 | later | {{issue:S1}} |

### Moving from Databricks

| Item | Size | Needs | 0.1.0 | Issue |
|---|---|---|---|---|
| [I1 Import notebooks, queries and jobs](i1-import-workspace.md) | Large | J1, Q2 | yes | {{issue:I1}} |
| [I2 Copy tables](i2-import-tables.md) | Large | C2, J1 | yes | {{issue:I2}} |
| [I3 Try a real move, and a guide](i3-real-import-check.md) (maintainer-only) | Medium | I1, I2, J2 | yes | {{issue:I3}} |

### Compatible API

| Item | Size | Needs | 0.1.0 | Issue |
|---|---|---|---|---|
| [P1 Check with Databricks' own libraries](p1-client-checks.md) | Medium | J1, Q1, B1 | yes | {{issue:P1}} |
| [P2 The rest of the API](p2-rest-of-api.md) | Large | P1 | later | {{issue:P2}} |

### Release

| Item | Size | Needs | 0.1.0 | Issue |
|---|---|---|---|---|
| [L1 Release pipeline](l1-release-pipeline.md) | Medium | F3 | yes | {{issue:L1}} |
| [L2 Security review](l2-security-review.md) (maintainer-only) | Large | I3, P1, J3, B3, B4, A3 | yes | {{issue:L2}} |
| [L3 Release 0.1.0](l3-release-0-1-0.md) (maintainer-only) | Medium | L1, L2 | yes | {{issue:L3}} |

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
