# Jobs and runs

A job is a saved set of steps. Each step runs a notebook, a Python file or SQL. Each time you start the job you get a run. A run records what happened and keeps the results.

## Make a job in the app

1. Open a notebook, save it and choose **Run on a schedule**. Or open **Jobs** and choose **New job**.
2. Say what to run and when. Your address is filled in for emails about failures. Remove it if you don't want them.
3. Save. The job opens, with its next start.

Add steps under **Steps**. The drawing shows which one waits for which. To run a different kind of thing, add a new step and delete the old one.

If a run fails, open it. The reason is at the top, and you can repair it from there. If someone else changed what the job runs, the job page names who saved it last and when. Look at the change, then confirm it. Until then the job doesn't run it.

The rest of this page does the same through the API, and explains the rules.

## Start a job through the API

First [enable running code](running-code.md). Save two notebooks called `load` and `count` in Shared. Have the first write a table and the second count its rows. Each has its own Python, so a variable in one is invisible to the other.

Use signed-in requests under `/api/2.2/`. Send this body to `POST jobs/create`.

```json
{
  "name": "Count orders",
  "tasks": [
    {"task_key":"load","notebook_task":{"notebook_path":"/Shared/load"}},
    {"task_key":"count","depends_on":[{"task_key":"load"}],
     "notebook_task":{"notebook_path":"/Shared/count"}}
  ]
}
```

If the answer is `{"job_id":7}`, send `{"job_id":7}` to `POST jobs/run-now`. If you get `{"run_id":12}`, read `GET jobs/runs/get?run_id=12` until the run ends. Look at `state.result_state` and the steps in `tasks`.

Steps with no dependencies can start together. By default `count` waits for `load` to succeed. Set `run_if` to `ALL_DONE` for cleanup or `AT_LEAST_ONE_FAILED` to handle errors. Other choices are `ALL_SUCCESS`, `NONE_FAILED`, `AT_LEAST_ONE_SUCCESS` and `ALL_FAILED`. Skipped steps do not count. If all dependencies were skipped, this step is skipped too.

## Access and results

The job uses its maker's access by default, whoever starts it. It stops working if that account leaves or loses access. For work that must continue, ask an administrator to choose a service account with the rights it needs.

To take over a job you can manage, review all its steps. Send the job ID and complete `new_settings` to `POST jobs/reset`. Include `"run_as":{"user_name":"mei@example.com"}` with your own sign-in name in the settings. This cancels waiting and active runs. Earlier runs cannot be repaired. Changing the owner alone leaves the account unchanged.

Use `jobs/run-now` with a job ID. Read the run with `jobs/runs/get` and pass a task's run ID to `jobs/runs/get-output`. In Python, `dbutils.widgets.get("count")` reads a parameter and `dbutils.notebook.exit("done")` ends the task successfully. Validate parameters before using them in commands. Put any `%pip` cells before the first code that runs.

**Everyone who can view a job can read its results**, including rows they could have no other way to read. Administrators can read them too. Check who has access before sharing a job. Results share a 500 MiB allowance per job. The oldest results go first. Runs stay for 60 days, unless an administrator chose another time, from 7 to 365 days, under **Administration** and **Jobs**. If that is shorter, older runs are deleted within an hour.

Use a service account for jobs that have to outlive their maker. If someone else changes a notebook, file or query that the job uses, the next run fails and says who changed it. Otherwise their code would run with your access. Look at the change, then save the job again to confirm it, for example with `jobs/update` and the same `tasks`. For a service account, an administrator does that. Replacing it with another object always needs a new confirmation. A run uses the versions it copied when it left the queue.

## Environments and files

Allow at least 3 GB of memory per private environment. Steps share the environment for the run. A run may wait for space.

Prefer the private environment that ends with the run. On an existing cluster, cancelling closes the task's Python. A program that escapes that session can live until the cluster stops. After a crash, check what a failed task already wrote before starting again.

Import ordinary `.py` and `.sql` files with workspace format `RAW`. A `spark_python_task` gets the file name in `sys.argv[0]` and its `parameters` in order. For example, pass `["{{job.parameters.count}}"]` and read `int(sys.argv[1])`. The file has `spark` and `dbutils`. Read printed text in `logs` and check `logs_truncated`. To install a package for just one Python, put `"libraries":[{"pypi":{"package":"humanize==4.12.3"}}]` on the task.

Give a `sql_task` a `warehouse_id` and either `file.path` or `query.query_id`. The account needs permission to use the warehouse. SQL alone needs no job environment. Use named parameters such as `:count`. Job values override task values, which override saved defaults. Statements in a file run in order. A failure stops the file and earlier writes may remain.

For one run, post `tasks` and an optional `run_name` to `jobs/runs/submit`. Choose access in `access_control_list` then. You cannot share or change it afterwards. Find it with `jobs/runs/list?run_type=SUBMIT_RUN`. To save one notebook with its results, call `jobs/runs/export` with its task ID as `run_id` and save `views[0].content` as an HTML file.

## Retry and repair a job

Set `max_retries` on a task for up to 20 extra tries. Use `min_retry_interval_millis` to wait between tries. A task’s `timeout_seconds` starts again on each try. Set `retry_on_timeout` to retry timeouts too. The job’s limit starts when the run leaves the queue and includes environment startup and retries. Changing this limit affects active runs. Zero means no limit.

Check for partial writes before repeating work. If the server lost contact with a running task, or Python or the warehouse stopped answering, no retry starts automatically. The step may already have written the rows. Repeating it could write them twice. Mend the source and confirm changes by another author by saving the job again. With `CAN_MANAGE_RUN`, post the following to `jobs/runs/repair` using your run ID.

```json
{"run_id":42,"rerun_all_failed_tasks":true}
```

This repeats failed, timed out and canceled tasks and tasks skipped because of them. To choose tasks yourself, replace `rerun_all_failed_tasks` with `"rerun_tasks":["load"]`. Add `"rerun_dependent_tasks":true` to repeat even successful downstream tasks. The repair uses the original settings and packages. Changes in `job_parameters` and `notebook_params` carry forward. Send the returned `repair_id` as `latest_repair_id` next time. Find earlier task IDs in `repair_history` and read their output with `runs/get-output`.

## Start a job on a schedule

Add one of these to a job. The first starts it every night at 2:00 in Berlin, the second every 6 hours.

```json
{"schedule":{"quartz_cron_expression":"0 0 2 * * ?","timezone_id":"Europe/Berlin"}}
```

```json
{"trigger":{"periodic":{"interval":6,"unit":"HOURS"}}}
```

The expression has six parts: second, minute, hour, day of the month, month and day of the week. A seventh for the year is optional. One of the two days must be `?`. `0 30 7 ? * MON-FRI` means 7:30 on working days, and `0 0 3 L * ?` 3:00 on the last day of each month. Its times must be at least a minute apart.

- **See when it starts next:** `GET /datawell/1/jobs/42/schedule` gives the next five times to whoever can view job 42. Look there after each change.
- **Pause it:** send the schedule again with `"pause_status":"PAUSED"`, and later with `"UNPAUSED"`. Runs during a pause aren't made up for. Whoever can manage the job can do this. You can still start it yourself.
- **The server was off:** when it is back, the job starts once, however many runs were missed. That can be shortly before its next usual time.
- **The run before still goes on:** the new one is skipped, which counts as a failure for messages. With `"queue":{"enabled":true}` it waits, but only one scheduled run at a time.
- **The clocks change:** a job for 2:30 runs once that night, at 3:00 if 2:30 is left out. A job for every hour follows the clock, so it runs in both hours if one comes twice.

DataWell can't tell you that it is off. Let something outside its computer look at `/healthz` and warn you.

## Hear when a job takes too long

This sends one message if a run takes longer than an hour. The run goes on.

```json
{"health":{"rules":[{"metric":"RUN_DURATION_SECONDS","op":"GREATER_THAN","value":3600}]},
 "email_notifications":{"on_duration_warning_threshold_exceeded":["team@example.com"]}}
```

The time begins when someone or the schedule starts the run, so waiting for another run counts. A repair begins anew. You can add both fields to a task too. Its time begins when the task does, for each try. To stop a run that takes too long, use `timeout_seconds`.

## Messages

Add this field to a job, a task or a one-off submission.

```json
{"email_notifications":{"on_failure":["team@example.com"]}}
```

You can also choose `on_start` and `on_success`. For a saved destination use `"webhook_notifications":{"on_failure":[{"id":"…"}]}`. A manager can change recipients during a run. Each event uses the current list for the job or matching task key. A message about a task names it after the job, such as `Count orders › load`. Messages leave out errors, parameters and output. If `DATAWELL_URL` is set, emails and Slack messages link to the run, and webhooks get the addresses of the run and its job. Only people who may see the job can open them. Messages about a one-time run from `jobs/runs/submit` have no link.

A queued run sends its start when it begins. A run that cannot start sends no start, only a failure. Timeouts, partial failures, cancellations and skips count as failures. This includes a step excluded by its condition. In `notification_settings`, set `no_alert_for_skipped_runs` or `no_alert_for_canceled_runs` to true to silence those events. Each try sends messages. Set `alert_on_last_attempt` on a task to hear only its first start and final outcome, and when a try takes too long. A repair begins a new round.

Anyone who can view run 12 can read `GET /datawell/1/jobs/runs/12/messages`. Check there for delivery failures. They are listed for seven days. Those to a destination go earlier if it is deleted.

There are no job pages yet.
