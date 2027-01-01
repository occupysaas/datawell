# J1: Jobs and runs

Status: proposed, waiting for the maintainer. This page is both spec and plan, as for K1, K3 and B2. Item: [J1](../../paths/j1-jobs-runs.md). Issue: [#26](https://github.com/occupysaas/datawell/issues/26).

## Intent

Work that someone does by hand in a notebook or the SQL editor runs by itself, in several steps, and leaves a record of what happened. It tries again after a passing fault. When something is wrong, the right people hear about it and can go on from the step that failed.

Programs written for Databricks' jobs create, start and watch them here with the same calls.

**Not in this item:** schedules and "it runs late" (J2), and pages to make and watch jobs (J3). Until J3, jobs are only for programs. Starting on new files, streaming, and everything under "Refused by name" below aren't planned for 0.1.0.

**What would make it a failure,** even if all operations answer: a job that runs twice without anyone asking for it, one that uses rights that nobody meant to give, or one that fails without a word.

## Approaches

What decides which step runs when:

1. **Our own, in the server, with PostgreSQL (proposed).** The queue, the steps and their states are tables. SQL statements and notebook cells work that way already, so locks, heartbeats and tidying up are known. Nothing new to install. We have to write the order of steps, retries and repair ourselves.
2. **An existing program for workflows, such as Apache Airflow.** It has all of that and much more. It also brings its own sign-in, its own pages, its own database tables and several processes, and people's code would run in its workers instead of our environments. Most of the work would be to hide it.
3. **One Python program for each job, which runs its steps.** Simple, but the one who decides about retries would be in the environment with people's code, and would be gone with it.

## Decisions

### Whose access a job uses

- **A job runs as one account, which is part of the job** (`run_as`). Usually that is whoever made it. An administrator can choose a service account instead: an account for programs, which nobody signs in to. Nobody can choose another person, administrators included.
- **Only that person changes what the job does.** That means its steps, packages, parameters, and where it runs. Someone else who may manage the job can take it over, and then it runs as them. So nobody puts work into a job that runs with a colleague's rights. What a job with a service account does is changed only by administrators.
- **The name, messages and access** can be changed by everyone who may manage the job.
- **When that person leaves,** or loses a right that the job needs, the job stops working: the next run fails at once, says why, and sends the job's messages for failures. Nothing passes to someone else by itself, because that would give away or mix up rights without anyone deciding it. Someone who may manage the job, or an administrator, takes it over. **Jobs that have to outlive a person should use a service account,** and the guide says so.
- **Rights are checked when a run starts, before each step and while it runs,** as for notebooks.

**What this doesn't protect from:** someone who may edit a notebook that a job uses writes code that runs with the job's rights, at night, without anyone looking. That is how notebooks work already, but here nobody clicks. So the answer for a job lists notebooks that others can edit, for J3 to show. Someone who may start a job can choose its parameters, and code that puts those into a command unchecked can be misused.

### Who sees and does what

| Right | May |
|---|---|
| `CAN_VIEW` | See the job, its runs and their results |
| `CAN_MANAGE_RUN` | Also start, cancel and repair runs |
| `CAN_MANAGE`, `IS_OWNER` | Also change, share and delete it, within the rules above |

`CAN_EDIT` is refused by name: it would be the same as `CAN_MANAGE` with the rules above.

- **A new job is seen only by its maker and administrators.**
- **Sharing a job shares the results of its runs.** They can hold rows that only the job's account may read. That differs from notebooks and SQL, where only whoever ran it sees a result. A job has no one who sits in front of it, and whoever has to repair it must see what went wrong. The answer of the permissions operation can't warn, so the guide does, and J3 will at the place where someone shares.
- **Administrators see them too,** for the same reason.
- **Making a job** needs the right to create environments, if a step runs Python. A job with only SQL steps needs the right to use its warehouse.

### Steps

- **Three kinds:** a notebook, a Python file, and SQL (a saved query or a file). Up to 100 in one job.
- **Ordinary files** in the workspace are new and come with this item, because Python and SQL steps need them: `.py` and `.sql`, up to 10 MiB, with the folders, rights and versions that notebooks have. The app lists and shows them, but doesn't edit them yet.
- **Order:** each step names those it waits for. Steps that don't wait for each other run at the same time, up to 4 in one run. Circles are refused when the job is saved.
- **`run_if`** says whether a step runs after the ones before it failed. All six values work, so "always clean up at the end" is possible.
- **The version counts.** A run writes down which version of each notebook, file and query it found at its start, and all of its steps and retries use those. Someone who edits meanwhile changes only the next run.
- **Parameters:** those of the job and those given at the start. A Python file gets them as arguments, SQL as named parameters, a notebook through `dbutils.widgets.get`. Of `dbutils`, this item makes only that and `dbutils.notebook.exit`, which sets the step's result. [B4](../../paths/b4-notebook-helpers.md) goes on from there. Of the values that Databricks fills in, `{{job.id}}`, `{{job.run_id}}`, `{{job.parameters.NAME}}` and `{{task.name}}` work. Others are refused when the job is saved.

### Where steps run

- **Each run gets an environment of its own,** made for it and deleted after it. Its steps share it, each with its own Python. So jobs don't disturb each other or someone's notebook, and nothing is left over. That costs memory: each takes 3 GB or more, and starting takes up to a minute. If the server is full, a run waits its turn, as clusters do.
- **A step can also name a cluster** that belongs to the job's account. It starts if it is off.
- **SQL steps** use the warehouse they name, as the job's account.
- **Packages** are those that a step names, as exact versions. A retry uses the same ones.

### Runs

- **Starting twice by accident:** a call with the same `idempotency_token` starts one run.
- **More than one run of a job at the same time** is refused unless the job allows it (`max_concurrent_runs`, usually 1). The extra run is recorded as skipped. With `queue.enabled`, it waits instead, for up to 48 hours.
- **Retries:** none, unless a step asks for them, as in the client library. Each try is recorded.
- **Time limits** for a step and for a run. Without one, the server's own limit counts (`DATAWELL_MAX_RUN_HOURS`).
- **Cancelling** stops what runs within about 10 seconds, or ends the environment.
- **When DataWell restarts,** steps that ran then fail and say so. They run again only if their step allows retries: the server can't know whether half the work was done, and adding the same rows twice is worse than a message. Steps that hadn't begun go on. The guide recommends one retry for steps that can safely run twice.
- **Repair** runs failed and skipped steps again, and those that wait for them, within the same run. It uses the job and its notebooks as they are now, because usually someone has just mended them. What succeeded isn't run again.
- **Results** are kept for 60 days, as is the record of a run: the text, tables and pictures of each cell, with the limits that notebooks have, and up to 500 MiB for one job. Then the oldest results go first, and the record stays. J3 can make the number of days a setting.
- **Messages** go to those whom the job names, when a run starts, succeeds or fails, through [N1](2026-12-30-n1-notifications-design.md). If it names nobody, nobody hears of it. Skipped and cancelled runs can be left out.

### Refused by name

All other kinds of steps (conditions, loops, starting another job, dbt, dashboards, JAR, wheels), Git as a source, several machines, continuous jobs, triggers, `health` rules, budget policies, and environment variables. `schedule` is refused until J2. So nobody believes that something works which doesn't.

## How it is built

- `internal/jobs`, with the 16 operations of `jobs` in version 2.2, and the same under 2.1, which the client libraries also use.
- Tables for jobs, runs, steps of a run, and tries. What ran is stored as it was at the start. Running a step needs a row that only one server process can hold, with a heartbeat, as for notebooks.
- `internal/notebooks` offers a session that belongs to a step instead of a page: all cells of one version, in order, ending at the first error. Results go to the tables that exist.
- `internal/sql` offers running a statement for an account without a request.
- `internal/compute` offers an environment for a run. It isn't listed among someone's clusters, and nobody else can use it.

### Steps of the work

Each is a pull request with tests. Those marked * get a second review.

1. Ordinary files in the workspace, and showing them.
2. * Tables, permissions, and the operations that make, change, list and delete jobs.
3. * Running notebook steps: order, environments, parameters, results, cancelling, restart.
4. * Python files and SQL steps, retries, time limits, repair.
5. Messages, tidying up, the guide, cases for the comparison tool, and a job in the preview check. It closes #26.

## Proof

- Each right in the table with a stranger, a viewer, a starter, a manager, an administrator and a service account, for every operation.
- Someone who may manage a colleague's job can't change its steps without taking it over, by any of `update`, `reset` and `repair`.
- The account is turned off, or loses the right to a notebook or cluster: before a run, between two steps, and during one.
- Two server processes at the same moment start one run once, and each step once. One of them dies at each point of a step.
- Every `run_if` value with steps that succeeded, failed, were skipped and were cancelled.
- A notebook that changes during a run, and a repair after it was mended.
- Results: 60 days, 500 MiB, and that someone who loses `CAN_VIEW` can't read them any more.
- In the preview check, with Spark: a job of three steps makes a table, one step fails, is mended and repaired, and the message arrives.
- The client library for Python makes, starts and waits for a job.

## Open until tried

- Whether several Pythons in one environment of the smallest size have enough memory. If not, a run does one step after the other at that size.
