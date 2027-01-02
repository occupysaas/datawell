# The compatible API

`api/compatible.json` describes the operations that programs written for Databricks call and that DataWell will have. Each roadmap item builds its own. **So far, those for people, groups, service accounts, tokens, permissions (A1), secrets (A2), clusters (K1), libraries of clusters (K3), workspace folders, notebooks and files (B1, J1), the catalog (C1), table permissions (C2), running SQL (Q1), saved queries (Q2), places for notifications (N1), and jobs with notebook, Python file and SQL tasks (J1) work.** Both 2.1 and 2.2 support `jobs/run-now` and `jobs/runs/` with `get`, `list`, `get-output`, `export`, `submit`, `repair`, `cancel`, `cancel-all` and `delete`. Use a task’s `run_id` for its output. Get older IDs from `repair_history[].task_run_ids` with `runs/get` or `runs/list?expand_tasks=true`. The others answer 404 with `ENDPOINT_NOT_FOUND`. [Decisions](decisions.md) says what DataWell does where the sources leave something open.

## Which operations

`api/operations.json` lists them by roadmap item. 0.1.0 has 129: people and access (A1), secrets (A2), environments (K1), libraries (K3), the catalog (C1), table permissions (C2), SQL (Q1), saved queries (Q2), notebooks and folders (B1), running commands (B2), places for notifications (N1) and jobs (J1). The rest waits for later items and [P2](../paths/p2-rest-of-api.md).

To add some, write their names there and run `cd api && npm ci && npm run generate`. The names are those of the methods in `service/<service>/interface.go` of the library.

## Where it comes from

A script reads paths, names, types and allowed values from the source of [databricks-sdk-go](https://github.com/databricks/databricks-sdk-go) (Apache-2.0), at the version and checksum in `api/tools/go.mod`. It takes no descriptions. In the contract, `x-source` names the method that each operation comes from.

The library is generated code, so it always looks the same. If a new version looks different, the script stops with an error instead of guessing.

**A test proves that the contract is right:** the library itself calls every operation with every field filled in. The mock server checks each field, and the library has to understand each field of the answer.

## The mock server

It answers every operation with made-up data, and refuses requests that don't fit the contract:

```bash
cd api/tools && go run ./mock
curl -H 'Authorization: Bearer x' 'http://127.0.0.1:8099/api/2.0/workspace/list?path=/'
```

It remembers nothing, and lists hold one thing.

## Workspace files (J1)

Import a UTF-8 `.py` or `.sql` file of up to 10 MiB with `workspace/import` and format `RAW`. With `AUTO`, notebook detection takes priority. Export a file with `RAW`, `SOURCE` or `AUTO` to get its exact bytes back. Files inherit folder permissions. Use `files` in permission paths. The app opens files read-only.

## Notebook formats (B1)

DataWell stores notebooks as raw UTF-8 Jupyter nbformat v4 JSON bytes (never PostgreSQL `jsonb`, so `U+0000`, key order, and unknown fields survive round-tripping).

- **Jupyter (`JUPYTER`):** follows [jupyter/nbformat](https://github.com/jupyter/nbformat) v4 at commit `cfb73afdd2a7f358953f2a34f747fd0d0e9d6288` (BSD-3-Clause). `JUPYTER` in and out preserves the exact cells, IDs, metadata, attachments, outputs, and unknown fields.
- **Databricks source (`SOURCE`):** rules come from Databricks' public documentation pages *Export and import Databricks notebooks* (`https://docs.databricks.com/aws/en/notebooks/notebook-export-import`) and *Develop code in Databricks notebooks* (`https://docs.databricks.com/aws/en/notebooks/notebooks-code`):
  - A source file begins with `<prefix> Databricks notebook source`, where `<prefix>` is `#` (Python, R), `--` (SQL), or `//` (Scala).
  - Cells are separated by `<prefix> COMMAND ----------` lines outside multiline string literals.
  - Cells in another language (such as `%md`, `%sql`, `%python`, `%scala`, `%r`, `%sh`, `%fs`, `%run`) prefix each line with `<prefix> MAGIC ` (or `<prefix> MAGIC` for blank lines).
  - `SOURCE` in and out preserves the same text, apart from line endings; `SOURCE` to `JUPYTER` keeps the same cells.
  - `JUPYTER` to `SOURCE` omits outputs because the text format has none, emits code cells starting with a language marker (`%sql`, `%md`, etc.) as `MAGIC` lines, and refuses raw cells, attachments, an unescaped separator line, or an unclosed multiline string before another cell with the 1-based cell number rather than silently losing data.

## Messages about jobs (N1, J1)

See [Jobs and runs](../jobs.md) for recipients and events. DataWell adds `GET /datawell/1/jobs/runs/{id}/messages` for viewers. Each entry gives the event, task key (empty for the run), time, status and either an address that the job names or the name of a destination. An entry for a destination covers all its addresses. Status is `waiting`, `sent`, `failed` or `unqueued`.

A `WEBHOOK` destination gets this as JSON when something happens to a run. The shape comes from Databricks' public documentation page *Add notifications on a job* (`https://docs.databricks.com/aws/en/jobs/notifications`, found by web search on 2026-12-30):

| Field | What it has |
|---|---|
| `event_type` | `jobs.on_start`, `jobs.on_success` or `jobs.on_failure` |
| `workspace_id` | Always `"1"` |
| `run.run_id`, `job.job_id` | IDs as text |
| `job.name` | The job's name |
| `task` | Ours: `{"task_key": …}`, only in a message about a step. |
| `links` | With `DATAWELL_URL`, the addresses of the run and its job, each with `text` and `href`. Otherwise empty. |

The header `X-DataWell-Message` has an ID that stays the same if a message is sent again. `X-DataWell-Time` says when it happened. A `SLACK` destination gets one `text`, as Slack's incoming webhooks take it.

A test message from the administration has the `event_type` `datawell.test` and no `run` or `job`. That one is DataWell's own.

## Differences to know

- **Permissions** of jobs, notebooks and others use one operation with the kind of thing in its path: `/api/2.0/permissions/{kind}/{id}`.
- **Required fields** are those that the library always sends. A server can still refuse others.
- **Names of path parts** are ours, because programs never send them.
- **Unity Catalog's own `api/all.yaml`** (0.8.0) has fewer fields for the same operations. It is stricter or knows more in these places, which C1 and C2 have to settle:

| Operation | Unity Catalog |
|---|---|
| Catalogs | Answers also have an `id`. |
| Create a table | Needs `columns`, and also takes `comment` and what a view is made of. |
| Read a table | Two more switches for materialized views and streaming tables. |
| Change a table | Needs `owner`, and answers with the table. |
| Change permissions | Needs `changes`. |
| Keys for a table | Needs `table_id` and `operation`, under `/api/2.1/` instead of `/api/2.0/`. |
