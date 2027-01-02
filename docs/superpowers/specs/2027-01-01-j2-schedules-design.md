# J2: Schedules and alerts

Status: approved by the maintainer on 2027-01-01. This page is both spec and plan, as for J1. Item: [J2](../../paths/j2-schedules.md). Issue: [#27](https://github.com/occupysaas/datawell/issues/27).

## Intent

A job starts by itself at the times that someone chose, such as every night at 2:00 in Berlin. Nobody has to remember it. If a run fails or takes too long, the right people hear about it.

Programs written for Databricks set schedules here with the same fields.

**Not in this item:** pages for schedules (J3), starting when a file, table or model changes, starting after another job, conditions in SQL, and jobs that run without a pause.

**What would make it a failure:** a run that starts twice for one time, a nightly job that quietly doesn't run, or a time that is an hour off without anyone knowing why.

## Approaches

1. **Our own, in the server, with PostgreSQL (proposed).** Each job has the time of its next run. The loop that already looks for runs takes those that are due. Making the run and setting the next time are one transaction, so two servers can't both do it. We have to work out the times ourselves.
2. **The clock of the computer (cron, systemd).** It knows nothing of accounts, rights or a second server, and its settings are outside the database and its backups.
3. **An extension for PostgreSQL, such as pg_cron.** It has to be installed in the database, which many hosted ones don't allow. It doesn't know the format that Databricks' programs send, nor a time zone for each job.

## Decisions

### When a job starts

- **Two ways to say it,** as in the client library: `schedule`, with an expression in Quartz's format and a time zone, and `trigger.periodic`, every so many minutes, hours, days or weeks. A job has one of them or none. Databricks' project templates use both.
- **The first periodic run** is one interval after the trigger was set or resumed.
- **At most once a minute.** An expression that can give two times closer than that is refused when the job is saved. So is one that never gives a time again.
- **Paused** (`pause_status`) means that no run starts by itself. Starting by hand still works. What would have run during a pause isn't made up for.
- **Changing or resuming a schedule** counts from then on.
- **`jobs/get` says when the next run is,** where the client library has a field for it. Our own API gives the next five times of a job, for whoever can see it, so that J3 can show them and people can check what they wrote.

### If the server was off

- **When it is back, it starts one run for what was missed,** however many there were. A nightly copy that was due at 2:00 then runs at 8:00 and not a day late. Five missed hourly runs become one, because the later ones would mostly repeat the first.
- The run notes when it was due, so that the delay can be seen.
- **DataWell can't tell anyone that it is off itself.** The guide says to watch `/healthz` from outside for that.

### When the clocks change

- **A schedule with fixed times runs once for each of them.** If 2:30 doesn't exist that night, the run starts at 3:00. If 2:30 comes twice, it runs the first time only.
- **A schedule for every hour or every few minutes goes on by real time,** with neither a gap nor a run twice for the same moment. Where the clocks shift by half an hour, as on Lord Howe Island, one distance is half an hour longer or shorter, because the job stays on the minutes that were chosen.
- Databricks' documentation warns that runs can be skipped or late then, and recommends UTC. Ours don't skip, so this differs on purpose. Time zones come with DataWell and don't depend on the computer.

### If the run before still goes on

- As for runs that someone starts (J1): usually only one at a time, and the extra one is recorded as skipped, with a message for failures unless that is turned off.
- With `queue.enabled` it waits. **Only one scheduled run of a job waits at a time.** Otherwise a job that is slower than its schedule would pile up runs.

### Whose access, and who changes it

- **A scheduled run uses the job's account,** as every run. If that account was turned off or lost a right, each run fails and says so, until someone takes the job over. Taking over keeps the schedule.
- **Everyone who may manage the job can change or pause its schedule.** They can already start it as often as they like, and pausing a colleague's job must be possible on the day that it causes trouble. What the job does stays with its account.

### Late

- **A limit for how long a run may take** (`health`, `RUN_DURATION_SECONDS`, greater than a number of seconds) sends one message when it is passed, by `on_duration_warning_threshold_exceeded`. The run goes on. Stopping it is what `timeout_seconds` is for.
- **The time counts from when the run was asked for or due,** so a run that waits for another or for room on the server is late too. For a run that makes up for a missed one it counts from when the server was back. A repair counts anew.
- Steps can have such a limit too. It counts from the start of the step.
- All other measures are about streaming and are refused.

### Refused by name

`continuous`, `triggers` (the list), `file_arrival`, `table_update`, `model`, `job_completion`, `sql_condition`, and the streaming measures in `health`.

## How it is built

- Migration: `jobs` gets `next_at`, and `job_runs` gets when it was due, which trigger started it, and when the warning went out.
- `internal/schedule`: reads an expression and gives the next time after a moment. It has no database and no clock, so every rule is a table of cases. It covers the whole format: seconds to years, lists, ranges, steps, names, `L`, `W` and `#`.
- The loop in `internal/jobs` takes jobs that are due with a lock that skips those another server has. In one transaction it makes the run as `run-now` does, without a person, and sets the next time. The database's clock decides.
- A job whose schedule can't be worked out any more, such as after a time zone was dropped, doesn't stop the others. It is logged and shown.
- `runs/get` and `runs/list` give `trigger: PERIODIC` and the schedule.

### Steps of the work

Each is a pull request with tests and gets a second review.

1. `internal/schedule`.
2. Starting runs, missed ones, pausing, rights, and the next times in the API.
3. Late messages, the guide, cases for the comparison tool, and a job with a schedule in the preview check. It closes #27.

## Proof

- Tables of cases for the format, for leap years, for both clock changes in zones north and south of the equator, and for a zone that shifts by half an hour.
- Two servers at the same moment, and one that dies at each point: each time gives one run.
- Off for a minute, a day and a month: one run. Paused meanwhile: none.
- A job slower than its schedule, with and without a queue.
- Each change of the schedule by a stranger, viewer, starter, manager and administrator, for jobs of a person and of a service account.
- One late message for a run that waits, one that works, and after a lost server. None for a run that ends in time.
- No required test waits for a real time. Tests set the next time in the database.

## Source

The format belongs to [Quartz](https://www.quartz-scheduler.org/), an open-source project. Databricks' client library links to its documentation. The maintainer allowed that documentation on 2027-01-01, on the condition that no commercial licence applies. Quartz's site and repository both give Apache-2.0. [CLEAN_ROOM.md](../../../CLEAN_ROOM.md) lists it. We don't use its code.
