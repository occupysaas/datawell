# Running people's code

DataWell can start an environment for each person or program that runs code: Spark in a container of its own. It's off until you turn it on. Programs can create clusters and run SQL over the [compatible API](compat/api.md), and people can run notebooks in the app. Programs can also start jobs with notebooks, Python files and SQL.

## Turn it on

`./preview.sh` in the [README](../README.md#try-it) does all of this, with the catalog and sample data. By hand:

You need Docker 28 or later, on a machine that does nothing else important. Podman doesn't work here. Each environment takes 3 GB of memory or more.

```bash
cd deploy/engines
docker compose --profile runner build spark runner
docker compose --profile runner up -d runner
cd ../..
docker compose -f compose.yaml -f compose.runner.yaml up -d
```

Administrators can then run notebooks and create clusters. To let others do it, open Administration, then Groups, and give a group the right to create compute environments.

## SQL

Everyone can run SQL in the warehouse called `SQL`, which is there from the start. A warehouse is a name with a size and an idle time: behind it, each person gets an environment of their own, and it starts with their first statement. That takes some seconds. The [catalog](engines.md) has to be connected, or there are no tables.

- **Only the person who ran a statement sees it and its result,** because the result can hold what was shared with that person only. Administrators don't see it either.
- **Results are kept in DataWell's database for one hour,** up to 25 MiB for one and 250 MiB for one person. The text of a statement is kept for 30 days.
- **Who may:** take the right to use SQL from a group in Administration, or share a warehouse of your own with fewer people over the permissions API.

### Saved queries

- **A saved query is private** until its owner shares it with a person, a group or everyone. Administrators see all of them.
- **Sharing gives the text, never the data.** Whoever runs the query needs their own rights to its tables. So the compatible API refuses `run_as_mode` `OWNER`.
- **Can use, can edit, can manage:** only those who can manage a query share or delete it. The API also has `CAN_READ`. Whoever can read a text can copy and run it, so the page treats it like "can use".
- **Deleted queries stay in the trash for 30 days.** Those who can manage them can take them back.
- **A chart is saved with its query.** Only the page shows it, because the compatible API has no field for it. It finds its columns by name, so give columns with the same name different ones with `AS`. Otherwise the chart can show another one after their order changes.
- **Queries with parameters** can be saved over the API, but the page can't run them yet.

### Results as a file

The page can download a result as CSV. If it shows all the rows, the file has exactly those. It loads at most 1,000, so for more the query runs again, for up to 100,000 rows or 25 MiB.

Text that a spreadsheet would run as a formula gets an apostrophe in front, because data from outside can hold such text. A program that needs the exact text should use the API.

## Notebooks

Open a notebook and choose **Run all**, or **Run** at a cell (Ctrl+Enter, on a Mac Cmd+Enter). If you have no running cluster, the page starts one or makes one, which can take a minute.

- **Who can run:** you need "can run" on the notebook, and a cluster of your own. Everyone else only reads.
- **Cells run one after the other and share their variables.** If one fails, those waiting behind it don't run.
- **Python is the usual language. `%sql` on the first line makes it a SQL cell,** also in a Python notebook. Python finds the result of the last SQL cell in `_sqldf`, and temporary views work in both.
- **If a cell ends with a value, it is shown,** unless it is `None` or a semicolon follows. And `display()` shows a table or a picture at any place. Tables show at most 1,000 rows. Pictures from matplotlib appear below the cell, if it is installed.
- **Stop** keeps the variables. **Restart Python** clears them. So does stopping the cluster, or restarting DataWell.
- **Only whoever ran a cell sees its result,** because it can hold rows that were shared with that person only. Administrators don't see it either. Results stay for 7 days after Python ended, up to 50 MiB for one person.
- **Save with results** puts them into the notebook. Then everyone who can read it sees them.
- **Running a notebook runs its code with your rights.** Someone who may change it could use that to read or change what only you may. The page says who changed it last, if that is known, and if someone changed it after you opened it. Let only people you trust edit notebooks that you run.

### Packages for one notebook

If [Python packages](#python-packages) are turned on, `%pip install pandas` installs one. It has to be alone in its cell. It counts only for you and this notebook, until its cluster stops. The cell shows the exact versions and their licences. If code ran already, restart Python afterwards.

The same names give the same versions, also much later. For a newer one, ask for it: `%pip install "pandas>=3"`.

### What doesn't work yet

- Scala, R, `%sh`, `%run`, `%fs` and `dbutils`.
- Interactive charts, such as those of Plotly, and widgets. Only tables, text and simple formatting are shown from HTML.
- **A single query that reads or changes tables for more than an hour** may fail, because the key for the tables that it began with ends after an hour. Shorter queries one after the other are fine, also in a cell that runs longer.

**Spark, Python and temporary files share the memory of one cluster.** If it runs out, Python or the whole cluster ends, and variables are gone. Then use a larger size, or load fewer rows with `toPandas()`. Your notebooks in the same cluster share that memory too, and 10 can be in use at once.

## Python packages

People can install packages in their own environments. It's off until you turn it on. `%pip install` [in a notebook](#packages-for-one-notebook) installs them for that notebook, and the [compatible API](compat/api.md) for a whole cluster.

```bash
cd deploy/engines
docker compose -f compose.yaml -f compose.packages.yaml --profile runner build spark runner packages
docker compose -f compose.yaml -f compose.packages.yaml --profile runner up -d runner packages
cd ../..
docker compose -f compose.yaml -f compose.runner.yaml -f compose.packages.yaml up -d
```

If the catalog is connected, add `compose.datawell.yaml` in `deploy/engines` and `compose.catalog.yaml` here, as [the guide to the engines](engines.md) says.

Then open Administration, then Python packages:

- **Where packages come from.** PyPI, or a source of your own. With your own source, nothing comes from PyPI. Set the names of its servers in `DATAWELL_PACKAGES_HOSTS` too: the page alone can't open the way to another server.
- **Minimum age.** PyPI's versions have to be 7 days old, unless you change that, because harmful ones are often found in the first days. A source of your own has no such rule, because many don't say how old a version is. So PyPI itself can't be entered as one.
- **Only approved packages.** People can then only ask for the names in your list. What those need comes with them.
- **Licences that need a look.** You can refuse packages under the GPL and similar licences, those that aren't open source, and those that state none. A package can state the wrong licence, so this doesn't replace a legal check.

**An environment never gets the internet.** A separate program fetches the packages, and only their finished files: it runs none of their code. The code runs in the environment of the person who asked, with that person's rights. So only that person or an administrator can choose them.

Set these in `deploy/engines/.env`:

| Setting | Meaning | Default |
|---|---|---|
| `DATAWELL_PACKAGES_HOSTS` | All servers that packages may come from, with ports and commas between them | `pypi.org:443,files.pythonhosted.org:443` |
| `DATAWELL_PACKAGES_NETWORKS` | The private network that your source is in, such as `10.1.2.0/24` | None |
| `DATAWELL_PACKAGES_SPACE` | Space for all packages, in MB. At least twice the next one. | 20480 |
| `DATAWELL_PACKAGES_SET` | Space for the packages of one environment, in MB | 5120 |
| `DATAWELL_PACKAGES_SPARE` | What the disk has to keep free, in MB | 2048 |

To keep the password of a source, DataWell needs `DATAWELL_ENCRYPTION_KEY` in the `.env` next to `compose.yaml`.

## Settings

Set these in `deploy/engines/.env`.

| Setting | Meaning | Default |
|---|---|---|
| `DATAWELL_RUNNER_MAX` | How many environments may exist | 10 |
| `DATAWELL_RUNNER_MEMORY` | Memory for all environments together, in MB | Three quarters of the machine's |
| `DATAWELL_RUNNER_RUNTIME` | `runsc` to use gVisor | Docker's usual one |
| `DATAWELL_RUNNER_RANGE` | Addresses for the environments' networks. Nothing else may use them. | 10.213.0.0/16 |

And these in the `.env` next to `compose.yaml`:

| Setting | Meaning | Default |
|---|---|---|
| `DATAWELL_IDLE_MINUTES` | After how many minutes an unused environment stops, from 10 to 43200. `0` means never. A cluster can have a number of its own. | 60 |
| `DATAWELL_MAX_RUN_HOURS` | How long one query or cell may run, up to 720 hours. | 24 |

An environment that stops loses its variables and temporary tables. Notebooks and tables stay.

## When the server is full

Whoever starts another environment waits, first come, first served, for up to 30 minutes. While someone waits, an environment that nobody used for 10 minutes makes room, unless its own idle time is `0`. If people often wait, use smaller sizes, a shorter idle time or a larger machine.

## How strong the walls are

An environment can reach the catalog and the files, and nothing else: not the internet, the machine, the databases, the storage or another environment. It isn't root, can't change its system, and has limits on memory, processors and programs. If packages are turned on, it sees its own ones in `/packages`, and can only read them.

**All containers share the machine's Linux kernel.** A flaw in it could let code out. Keep the machine updated. If people whom you don't trust run code, install [gVisor](https://gvisor.dev/docs/user_guide/install/), which puts another layer in between, and set `DATAWELL_RUNNER_RUNTIME=runsc`. The runner refuses to start if gVisor is missing, rather than going on without it. In gVisor, code that reaches the limit on programs or memory can end its whole environment, not only itself. Others aren't affected.

**The runner controls Docker, which is as good as control of the machine.** It has no network. Only DataWell can ask it for something, and only for a name and a size.

**Whoever takes over DataWell's server can use every environment,** because Spark has no sign-in of its own. That gives them the environments, not the machine.

`deploy/engines/isolation/check.sh` tries to break out, with and without gVisor. CI runs it on every pull request. It only tries what we thought of: nobody from outside has tried yet. [Trying to break out](break-out-test.md) says how.

## Turn it off

Delete the clusters first, because Compose doesn't know the environments. Then run `docker compose --profile runner down` in `deploy/engines`, and start DataWell without `compose.runner.yaml`.

## Jobs

Use `jobs/run-now` with a job ID. Read the run with `jobs/runs/get` and pass a task's run ID to `jobs/runs/get-output`. In Python, `dbutils.widgets.get("count")` reads a parameter and `dbutils.notebook.exit("done")` ends the task successfully. Validate parameters before using them in commands. Put any `%pip` cells before the first code that runs.

**Everyone who can view a job can read its results**, including rows they could have no other way to read. Administrators can read them too. Check who has access before sharing a job. Results share a 500 MiB allowance per job. The oldest results go first. Runs stay for 60 days.

Use a service account for jobs that have to outlive their maker. Save the job again after reviewing changes someone else made to a notebook, file or query. Replacing it with another object always needs a new confirmation. A run uses the versions it copied when it left the queue.

Prefer the private environment that ends with the run. On an existing cluster, cancelling closes the task's Python. A program that escapes that session can live until the cluster stops. After a crash, check what a failed task already wrote before starting again.

Import ordinary `.py` and `.sql` files with workspace format `RAW`. A `spark_python_task` gets the file name in `sys.argv[0]` and its `parameters` in order. For example, pass `["{{job.parameters.count}}"]` and read `int(sys.argv[1])`. The file has `spark` and `dbutils`. Read printed text in `logs` and check `logs_truncated`. To install a package for just one Python, put `"libraries":[{"pypi":{"package":"humanize==4.12.3"}}]` on the task.

Give a `sql_task` a `warehouse_id` and either `file.path` or `query.query_id`. The account needs permission to use the warehouse. SQL alone needs no job environment. Use named parameters such as `:count`. Job values override task values, which override saved defaults. Statements in a file run in order. A failure stops the file and earlier writes may remain.

For one run, post `tasks` and an optional `run_name` to `jobs/runs/submit`. Choose access in `access_control_list` then. You cannot share or change it afterwards. Find it with `jobs/runs/list?run_type=SUBMIT_RUN`. To save one notebook with its results, call `jobs/runs/export` with its task ID as `run_id` and save `views[0].content` as an HTML file.

### Retry and repair a job

Set `max_retries` on a task for up to 20 extra tries. Use `min_retry_interval_millis` to wait between tries. A task’s `timeout_seconds` starts again on each try. Set `retry_on_timeout` to retry timeouts too. The job’s limit starts when the run leaves the queue and includes environment startup and retries. Changing this limit affects active runs. Zero means no limit.

Check for partial writes before repeating work. If the server lost contact with a running task, or Python or the warehouse stopped answering, it leaves that decision to you. Mend the source and confirm changes by another author by saving the job again. With `CAN_MANAGE_RUN`, post the following to `jobs/runs/repair` using your run ID.

```json
{"run_id":42,"rerun_all_failed_tasks":true}
```

This repeats failed, timed out and canceled tasks and tasks skipped because of them. To choose tasks yourself, replace `rerun_all_failed_tasks` with `"rerun_tasks":["load"]`. Add `"rerun_dependent_tasks":true` to repeat even successful downstream tasks. The repair uses the original settings and packages. Changes in `job_parameters` and `notebook_params` carry forward. Send the returned `repair_id` as `latest_repair_id` next time. Find earlier task IDs in `repair_history` and read their output with `runs/get-output`.
