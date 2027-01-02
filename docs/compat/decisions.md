# Decisions about compatible behavior

Where the [permitted sources](../../CLEAN_ROOM.md#permitted-sources) leave something open, DataWell does this.

## People, groups and tokens (A1)

| What | DataWell |
|---|---|
| Who may list people and groups | Administrators only. Everyone may ask who they are themselves (`Me`). |
| Groups in groups | Not possible. Members are people and service accounts. |
| Filters in lists | One comparison with `eq`, `ne`, `co` or `sw`. |
| Longest page | 1000 entries, and 100 if `count` isn't given. |
| Changing `userName` | Refused, because it is how someone signs in. |
| `groups` and `roles` of a person | Ignored when a person is made or replaced. Change the group instead. A `PATCH` that names them is refused. |
| Built-in groups | They are called `admins` and `users`, and keep their names. |
| Deleting a person | The account is turned off and no longer listed. Making the same address again brings it back. |
| Tokens for only some operations (`scopes`) | Refused, rather than making a token that can do more than asked. |
| Token without `lifetime_seconds` | It doesn't end by itself, unless it was made with a token that does. |

## Permissions (A1)

| What | DataWell |
|---|---|
| Who sees who may do what | Whoever can manage the object. |
| An object that someone may not see | The same answer as for one that doesn't exist: 404. |
| `PUT` without an owner | The owner stays. |
| What people may do by default | Read. When something is shared with everyone, they get the lowest level that shows it: `CAN_READ`, or `SELECT` for tables. Changing and deleting has to be given to a person or group. Things that aren't shared stay hidden, and people manage what they make themselves. The maintainer chose this on 2026-12-30; B1, J1 and C2 follow it. |
| Changing what `admins` may do | Refused. They can manage everything. |

## Clusters (K1)

| What | DataWell |
|---|---|
| What a cluster is | One environment on one machine, for one person or service account. Several workers are refused. |
| Node types | `small` (3 GB, 2 cores), `medium` (6 GB, 4 cores) and `large` (12 GB, 8 cores). |
| Versions | One. It is also given to programs that ask for one with long support. |
| Who may create one | Administrators, and whoever has `allow-cluster-create`. Only administrators can make one for someone else. |
| Permission to attach | It shows the cluster and how it is doing. Code of a second person never runs in it. |
| Settings that DataWell can't honor | Refused, with the name of the setting. |
| A cluster without `autotermination_minutes` | It stops after the server's idle time, usually 60 minutes, and the answer says so. The client library says that such a cluster never stops. `DATAWELL_IDLE_MINUTES=0` does the same here. `0` for one cluster means never. |
| No room for another | It is `PENDING` until there is, for up to 30 minutes, and `state_message` says why. Then it ends with `CLUSTER_OPERATION_TIMEOUT`. Meanwhile, a cluster that was idle for 10 minutes can end to make room, with `INACTIVITY`, unless its own number is `0`. |
| A size that this server never has room for | Refused. |
| Editing a running cluster | It starts again if its size or person changes. A new name alone doesn't interrupt it. |
| Someone's account is turned off | Their clusters stop, usually within 15 seconds. |
| Who may do what with one | `CAN_ATTACH_TO` to see it, `CAN_RESTART` to start and terminate it, `CAN_MANAGE` to change or delete it and take it over. Only administrators can give it to someone else. |
| A cluster that ended by itself | `TERMINATED`, with `DRIVER_UNREACHABLE` as the reason. |

## Libraries (K3)

| What | DataWell |
|---|---|
| Kinds | Only `pypi`, and only packages that are ready built. `jar`, `maven`, `cran`, `egg`, `whl` and `requirements` are refused by name. |
| `repo` | Refused, unless it is the source that an administrator set. |
| Who may choose them | The person whose code runs in the cluster, with `CAN_MANAGE`, and administrators. Anyone else could run code with that person's rights. |
| Another person takes the cluster over | Its libraries are gone, for the same reason. |
| Versions | The first time, the exact version of every package is written down. Later starts and other clusters with the same names get the same ones. |
| Versions from PyPI | At least 7 days old, unless an administrator changes that. |
| One that fails | `FAILED`, with the reason. Those that worked before stay, also after a restart, and so does an earlier version of the same one. Installing it again tries again. One that an administrator's rules forbid fails alone. A cluster that runs keeps what it has until it stops. |
| A cluster that doesn't run | Its libraries are `PENDING`, and come with the next start. |
| Removing one | `UNINSTALL_ON_RESTART` while the cluster runs, and gone at once if it doesn't. A name counts, whatever its version. |

## Folders, notebooks and files (B1, J1)

| What | DataWell |
|---|---|
| `/` and `/Users` | Always exist and are not objects (no row in `objects`, so no permissions pass down). Everyone may list them and sees only what they may; nobody can share, move, or delete them. |
| `/Users/<email>` or `/Users/<application_id>` | Created lazily on first workspace use; the owner has `CAN_MANAGE` and others do not see it (except administrators, who see everything). |
| `/Shared` | Everyone (`users`) has `CAN_READ`; only administrators may change its permissions, and `everyone` always keeps at least `CAN_READ`; nobody can move or delete it. |
| New items in `/` | Administrators only. |
| `/Workspace/...` prefix | Normalized identically to `/...`. Nothing directly in `/` can be named `Workspace`. |
| Segment names & paths | Up to 255 characters; non-empty; case-sensitive; no `/`, control characters, bidirectional overrides, `.`, or `..`. A single trailing `/` is ignored; two slashes in a row (`//`) are refused. |
| Hidden folders | A notebook or file shared without its folder still opens by its path (`GET /datawell/1/workspace/shared` lists such items). Everything else below a hidden folder returns 404 before revealing what exists there (including `list`, `mkdirs`, and new imports). When someone manages a shared notebook, `GET /api/2.0/permissions/...` still shows who has inherited access from above while omitting `inherited_from_object` for hidden ancestors. |
| Formats | `AUTO` recognizes Jupyter nbformat 4 and the Databricks source header before trying an ordinary file. It exports notebooks as `SOURCE`. Use `RAW` to import a file even when its text looks like a notebook. |
| Files | Case-sensitive `.py` and `.sql` names only, including after a move. UTF-8 text, no notebook language. `RAW`, `SOURCE` and `AUTO` exports preserve every byte, including any BOM and line endings. Other formats are refused by name. |
| Jupyter through `SOURCE` | A Jupyter code cell starting with `%md` or `%md-sandbox` becomes a markdown cell when converted through `SOURCE`, and a code cell that already has `MAGIC` lines loses that prefix. |
| `notebooks_modified_after` | Milliseconds; shows notebooks modified at that timestamp or later (`>=`). Folders and files are always shown. |
| Largest content | 10 MiB after base64 decoding (`413 MAX_REQUEST_SIZE_EXCEEDED` above that); `import` and `save` allow a 15 MiB JSON request body while other operations keep the 1 MiB limit. |
| Overwriting | Preserves `object_id`, creation time, and permissions; creates a new version when content or language changes. Never replaces a folder or changes the object kind. |
| Deleting non-empty folders | Requires `recursive: true` and `CAN_MANAGE` on the folder; deletes the whole subtree atomically or nothing. |
| Versions | Full copy per save stored as exact file bytes or raw notebook nbformat v4 bytes in PostgreSQL (preserving U+0000, key order, and unknown fields; deduplicated by SHA-256), with `language` recorded only on notebook versions. Retains the last 100 versions and all versions from the last 30 days. The native save, history and restore operations are for notebooks only. Viewing old versions requires `CAN_EDIT`. Restoring creates a new version with the target version's language, requires `CAN_EDIT`, and checks `baseVersion` (409 on conflict), like a save. |
| Moving, renaming, versions, shared list, locking | Under `/datawell/1/workspace/...` in `api/openapi.json`. One PostgreSQL advisory lock covers the workspace: moves, deletes, and A1 permission changes on `directories`, `notebooks` and `files` take it exclusively; creates and saves share it and check rights after acquiring it. Notebook content and outputs are returned only as JSON, never served as an HTML page. |

## Catalog (C1)

| What | DataWell |
|---|---|
| Where permissions live | DataWell keeps grants in `catalog_grants` and answers Unity Catalog's OPA-format permission questions on an unpublished internal port (`DATAWELL_CATALOG_POLICY_ADDR`). When DataWell is down, Unity Catalog refuses everything. |
| Matching people in the catalog | Strictly by DataWell's numeric `user_id` stored as `external_id`. Before exchanging a token, DataWell reads the catalog account for that address and refuses if `external_id` differs. Service accounts use `<application_id>@service.invalid`, and no ordinary account may use `@service.invalid` or `admin`. |
| Invisible catalogs, schemas and tables | Return `404` (`RESOURCE_DOES_NOT_EXIST`) on reads, changes, deletes, parent-scoped lists and temporary table credentials, and `table_exists: false` on `tables/{full_name}/exists`. Visible objects without sufficient rights return `403`. |
| Default catalog access | Everyone has `USE_CATALOG` on `main`, and sees nothing inside unless owned or granted. Administrators can do everything and lose access on the next request when administrator status is removed. Owning a table does not include `USE_SCHEMA` or `USE_CATALOG`. |
| Creating tables through the API | Only `EXTERNAL` tables, by administrators, with `storage_location` inside a registered external location and not overlapping any existing catalog, schema or table. `MANAGED` tables are created from Spark (which requires owning the schema, being an administrator, or `MANAGE` with `ALL_PRIVILEGES`). |
| `columns` and `comment` on table creation | `columns` may be omitted for `DELTA` tables (sent as `[]` to Unity Catalog). `comment` is refused by name because it is not in the compatible request contract. |
| Updating a table | Owner changes only; returns `{}` to match the compatible contract. |
| Unsupported fields vs detail switches | Behavior-changing fields Unity Catalog 0.8.0 does not honor (`connection_name`, `provider_name`, `share_name`, `options`, `isolation_mode`, `enable_predictive_optimization`, `custom_max_retention_hours`, `managed_encryption_settings`, `secret_storage`) are refused by name (`400`). Read switches that only add optional detail (`include_browse`, `include_unbound`, `include_delta_metadata`, `include_manifest_capabilities`) are ignored. |
| `current-metastore-assignment` | Implemented by DataWell; `workspace_id` is always `1` and `default_catalog_name` is `main`. |
| `table-summaries` | Implemented by DataWell over visible schemas and tables, sorted by schema then table, with SQL `LIKE` matching (`%`, `_`, `\` escape) and cursor pagination (`max_results <= 100`). |
| Temporary table credentials | Compatible endpoint `/api/2.0/unity-catalog/temporary-table-credentials` is forwarded to Unity Catalog's `/api/2.1/unity-catalog/temporary-table-credentials`. |
| Ownership lookup cache | Table owners are listed once per schema as `datawell@service.invalid` and cached for 5 seconds; changes made through DataWell invalidate the cache immediately. |
| Catalog not configured | All catalog operations return `503 TEMPORARILY_UNAVAILABLE` with a clear message; `/.well-known/openid-configuration` stays `404`. |

## Table permissions (C2)

| What | DataWell |
|---|---|
| Who may share | The owner of a thing or of something above it, whoever has `MANAGE` on either, and administrators. |
| `ALL_PRIVILEGES` | Every right that can be given by name, except `MANAGE`. Someone who has it can't share. |
| `MANAGE` | Share, change, delete and give away. Reading isn't included, but the holder can give themselves `SELECT`, which the history shows. They can also become the owner, and stay it after losing `MANAGE`. The history has that if it went through DataWell. A change sent straight to the catalog, as Spark can, is only in the log of the catalog. |
| `CREATE_TABLE` | Refused for someone without `MANAGE`, `USE_SCHEMA`, `SELECT` and `MODIFY` on the same schema or catalog. The catalog doesn't say who made an unfinished table, so others could open it. |
| Rights that DataWell doesn't have, such as `BROWSE` | Refused by name. |
| The catalog `main` | Everyone has `USE_CATALOG`, shown for `account users`. It can't be removed. |
| Names for everyone | `account users` and `users`. Answers say `account users`. |
| Who sees rights | Whoever may share sees all. Others who may see the thing see their own and those of their groups, and can ask only about those. The effective list treats each level above a thing the same way. |
| Removing a right that isn't there | Fine. One that comes from above stays, and the effective list says where from. |
| `max_results` for grants | Counts people and groups, not rights. Without it, all are returned. |
| A removed account | Loses the rights that others gave it, also if it is made again. What it owns stays its own until an administrator gives that to someone else, as for notebooks. |

## Running SQL (Q1)

| What | DataWell |
|---|---|
| A warehouse | A name, a size and an idle time. Everyone who uses it gets an environment of their own, so its state, starting and stopping are about yours. Whoever has `CAN_MANAGE` stops everyone's. |
| Who makes warehouses | Administrators. There is one from the start, `SQL`, which everyone may use. A new one starts for whoever makes it. |
| Sizes | `2X-Small`, `X-Small` and `Small` are the same. `Medium` and `Large` are larger. Others are refused, because a warehouse runs on one machine. A new size counts from the next start. |
| `auto_stop_mins` | 0 or 10 to 43200. Without it, the server's own idle time. |
| `enable_photon`, `enable_serverless_compute`, more than one cluster, channels, `query_tags` | Refused by name. `CLASSIC` and `PRO` are the same. |
| `disposition` and `format` | `INLINE` and `JSON_ARRAY`. Others are refused by name. |
| Text of values | As Spark writes it. `BINARY` is Base64. Lists, maps and structs are JSON. |
| A result over 25 MiB | The statement fails. `row_limit` and `byte_limit` cut it off instead, and `truncated` says so. |
| No rows | One empty `data_array`, and `total_chunk_count` 0. |
| Who sees a statement | Only the person who ran it. For others it doesn't exist. |
| How long | A result for an hour, or less for someone with more than 250 MiB of them. Then the statement is `CLOSED`. |
| Each statement | Has a session of its own, so `USE`, `SET` and temporary views don't last. |
| At once | 10 for each person. More get 429. |
| Cancelling one that has ended | Fine, and changes nothing. |
| A restart of DataWell | Statements that ran then fail within about a minute. They aren't run again, and their environment stops. |
| Longer than an hour | The key for the catalog ends after an hour, so a statement that then still changes a table may fail. |
| `VARIANT` columns | Without `type_name`, because the client library has none for it. `type_text` says it. |
| Parameters | Need a `type` that isn't a list, map or struct. Without one they are text. |

## Running notebooks (B2)

| What | DataWell |
|---|---|
| Whose cluster | Only one's own. Running needs `CAN_RUN` on the notebook and `CAN_ATTACH_TO` on the cluster. |
| A session | One Python for each person, notebook and cluster, with one Spark session for Python and SQL. It ends when the cluster stops, and never moves to another one. |
| Order | One cell after another. If one fails, the rest of the queue is dropped. |
| The first line | `%sql`, `%python` and `%pip` work. `%md` is text. `%scala`, `%r`, `%sh`, `%run` and `%fs` are refused by name. |
| `_sqldf` | The result of the last SQL cell, in Python. |
| `%pip` | Only `install` with names and versions, alone in its cell. Options, addresses and files are refused. It counts for one session. |
| Python after `%pip` | Isn't restarted by itself. The cell says if it has to be. |
| Who sees a result | Only the person who ran the cell, until they save the notebook with results. |
| Limits for one cell | 1 MiB of text, 8 MiB and 500 results in all, 1,000 rows of a table. |
| How long results stay | 7 days after the session ended, and 50 MiB for one person. |

## Notifications (N1)

| What | DataWell |
|---|---|
| Who hears of a job if it names nobody | Nobody, as in the client library. The form for a new job fills in its maker for failures. |
| Kinds of destinations | `EMAIL`, `SLACK` through an incoming webhook, and `WEBHOOK`. Others are refused by name. |
| Who may see destinations | Administrators see their settings. Everyone else sees names, types and IDs. Nobody sees a webhook's address, name or password again. |
| Changing a `config` | The new one replaces the whole earlier one. A password that isn't sent again is gone, so it can never go to a new address. |
| Changing the type | Refused. |
| Longest page | 100 destinations, which is also the usual size. |
| Email addresses in one destination | Up to 50. |
| IDs in messages | Text, because large numbers lose digits in JavaScript. |
| Errors, parameters and output of a run | Never in a message, because they can hold data from tables. |
| When a message can't be sent | Tried again after 1 minute, 5 minutes, 30 minutes, 2 hours and 6 hours. Most answers with 4xx, and redirects, end it at once. |
| Test messages | DataWell's own operation, for administrators. They wait in line like the others, but are tried only once. |
| Someone named twice | One email. |
| An address of an account that is turned off | No email. |

## Jobs (J1)

The [design](../superpowers/specs/2027-01-01-j1-jobs-runs-design.md) says why.

| What | DataWell |
|---|---|
| Versions of the API | 2.1 and 2.2 give the same answers. A job has up to 100 tasks, so tasks never need pages. |
| `run_as` | Always shown. Yourself, or a service account if you are an administrator. Never another person, for administrators too. |
| Who changes what a job does | The person it runs as, or only an administrator if it runs as a service account. So a program that makes jobs as a service account needs one that is an administrator. This covers everything except name, description, tags, messages and access. Whoever else may manage the job takes it over with `jobs/reset`, all settings, and themselves as `run_as`. |
| Notebooks, files and queries of a job | Each save by that account confirms the versions that they have then. What is missing, or what the account may not run, is refused for a new job, for a change of what it does, and when someone takes it over. Another save takes its confirmation away. |
| `jobs/update` | `tasks` and `job_clusters` are merged by their keys, and every other field is replaced. `fields_to_remove` is applied first. |
| `CAN_EDIT` | Refused. It would be the same as `CAN_MANAGE`. |
| `max_concurrent_runs` | 1 if it's left out. |
| `max_retries` | Allow 0 to 20 extra tries per task per repair. Retry failures and, with `retry_on_timeout`, timeouts. A cancellation or loss of access stops retries. So does any end that nobody can be sure of, such as a server, Python or warehouse that stopped answering, because the work may be done already. The exception is a step stopped at its own limit: its environment is replaced first. |
| `timeout_seconds` | A task gets a fresh limit each try. The current job limit includes environment startup and retry waits. Time in the queue is free. Zero removes the limit. What ended by itself before it was stopped keeps its result. |
| `runs/repair` | A step that succeeded runs again only if `rerun_tasks` names it or the call asks for `rerun_dependent_tasks`. If Python of an earlier try may still run in an existing cluster, the cluster has to restart first. Keep the run, its definition and unselected results. Copy selected sources again after checking confirmation. Only the newest try counts. SQL waits until the statement of the try before has ended. Count retention from the new end. |
| `new_cluster`, `job_clusters` | All tasks of a run share one environment, so the sizes must be the same. |
| `{{...}}` in parameters | `job.id`, `job.run_id`, `job.parameters.NAME` and `task.name`. Others are refused. |
| Any other field | Refused by name, so that nobody believes that it works. A field that comes twice is refused too. |
| Starting a job | A caller can reuse an `idempotency_token` for the same job, even after deleting the run. A full job skips the run or queues it for up to 48 hours. |
| Parameters | `notebook_params` replace matching base values. Job parameters take precedence. Substitute references once. |
| `run_if` | Roots always run. Ignore skipped predecessors unless all were skipped, in which case skip the task. A cancellation or timeout counts as failure. Up to four tasks run at once. |
| Unknown outcome | After loss of a holder, end its private environment before continuing. Fail tasks that had started and avoid their existing clusters for the rest of this run. |
| `jobs/delete` while a run is active | Deletes the run too. What it does stops within about 15 seconds, and its environment ends. |
| Results | `run_page_url` is empty. Notebook exit text is limited to 1 MiB. A failed task with only successful final tasks gives `SUCCESS_WITH_FAILURES`. |
| Confirmed sources | A later save by the account counts only for the same object. Files and notebooks also match by content hash on that object. Saved queries match by version. |
| Python files | Execute as `__main__` in a separate Python with the basename first in `sys.argv`. An empty or zero exit succeeds. Task packages need exact versions. |
| SQL tasks | All statements of a file share one session, so a temporary view stays for the next. The warehouse and copied text appear in `sql_output`. A successful file also shows its last table in `file_output.query_result`. Null cells omit `string_value`. No statement links or lookup keys are issued. |
| `runs/export` | `CODE` and `ALL` give the same self-contained HTML up to 50 MiB. HTML results appear as text. Choose a single notebook task. |
| `runs/submit` | The caller, administrators and accounts granted access at submission see a `SUBMIT_RUN`. It has no public job ID. Its access and definition are fixed. The token belongs to the caller and lasts 60 days after the run ends. |
| Run messages | Use the current job and task recipients at each transition, including repairs. A partial failure, timeout, cancellation or skip counts as failure. Task settings can silence intermediate attempts. A webhook about a submitted run has no `job_id`. With `DATAWELL_URL`, messages link to the run. |

## Secrets (A2)

The operations and levels follow Databricks' public documentation pages *Secret management* and *Secrets API* (`https://docs.databricks.com/aws/en/security/secrets/` and `https://docs.databricks.com/api/workspace/secrets`, read on 2027-01-02).

| Question | DataWell |
|---|---|
| Who may make a scope | Administrators, and whoever may create clusters. |
| `scopes/list` | Only scopes that the caller may use. To anyone else, a scope looks like one that doesn't exist, except that its name is taken. |
| `initial_manage_principal` | `users` gives everyone `MANAGE`. The maker has it in any case. |
| `scope_backend_type` | Only `DATABRICKS`, which means DataWell's own store. |
| Limits | 1,000 scopes, 1,000 secrets in each, 128 KiB for a value. An empty value is refused. |
| Names | Capitals make no difference. A secret keeps the spelling that it was first saved with. |
| `dbutils.secrets` | `get`, `getBytes`, `list` and `listScopes`, in Python. The server checks the rights of the account that the code runs as at every call. They work only while a cell runs, at most 1,000 times in one. Errors are Python's own: `LookupError` if there is none or it is hidden, `PermissionError`, and otherwise `RuntimeError`. |
| Blacking out | Results show `██████` for a value that this Python asked for: as it is, each of its lines, in Base64, in hexadecimal, in an address, in JSON, in HTML, and as Python writes text and bytes. Values and lines with fewer than 4 characters aren't blacked out. A value over 4 KiB is not looked for in addresses and in HTML, apart from its lines. One Python can hide one value of any size, and 3 MiB of these forms in all. Beyond that it gets no further secret. |
| `{{secrets/…}}` in a cluster's settings | Refused, because everyone on the cluster could read them there. |
| `acls/list` | Only access that the scope itself has, also an administrator's own if they made it or got it. That administrators can manage every scope isn't listed. |
| `principal` | An address, then a service account's application ID, then a group's name, whichever fits first. |
| The last one with `MANAGE` | Can be taken out. Administrators can still manage the scope. |
| Permissions operations | `/api/2.0/permissions` doesn't know scopes. They have `acls`. |
| No `DATAWELL_ENCRYPTION_KEY` | Saving and reading a value answer 503. |
