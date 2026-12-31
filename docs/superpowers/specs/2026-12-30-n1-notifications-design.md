# N1: Notifications

Status: approved by the maintainer on 2026-12-30, for [N1](../../paths/n1-notifications.md). This page is both spec and plan.

## Intent

When a job fails or runs late, the right people hear about it without looking. Jobs come later (J1, J2). This item builds the part that sends, and the places it sends to.

## Approaches

1. **A queue in PostgreSQL, sent by the server (picked).** A message is stored together with the change that caused it, so neither a restart nor a mail server that is down loses it. Gidora's webhooks work the same way.
2. **Send at once, without a queue.** Less code, but a short outage loses the message about a failed job, which is the one that matters.
3. **A separate message service.** One more thing to run, for a few messages an hour.

## Decisions

### Which events are on by default

**None in the API.** The client library says that nothing is sent if a job names nobody, and moved programs expect that. **The form for a new job (J3) fills in its maker's address for failures,** visible and easy to remove. Starts and successes stay empty.

### Events

`internal/notifications` knows four: a run started, succeeded, failed, or took longer than its limit. J1 and J2 decide when they happen and to whom they go. This item offers one function that adds messages within the caller's transaction. Events about streaming and maintenance are refused until something can cause them.

### Places to send to

- The compatible operations `Create`, `Delete`, `Get`, `List` and `Update` of `notification-destinations`. Jobs name a place by its ID.
- **Three types:** `EMAIL`, `SLACK` through an incoming webhook, and `WEBHOOK`. Whisperwell plans a Slack-compatible webhook, which S2 tests. Other types are refused by name.
- **Administrators** add, change and delete them, and see their settings. Everyone else may list names, types and IDs, so that they can choose one for a job.
- **Addresses, names and passwords of webhooks are never shown again.** Answers only say that they are set. An address is a secret: whoever has it can post.
- **They are stored encrypted,** with AES-256-GCM and a key from `DATAWELL_ENCRYPTION_KEY`. A copy of the database alone doesn't reveal them. Without the key, webhooks are refused with a message that says what to set, and email still works. A2 can use the same small package for its secrets.
- Deleting one drops what waits for it.

### What a message says

- The job's name, what happened, when, and a link to the run. **Never the error's text, parameters or output,** because those can hold data from tables. People who may open the run see them there. A webhook gets the time in the header `X-DataWell-Time`, so that the body stays as Databricks' documentation describes it.
- Emails are in the reader's language if the address belongs to an account, and otherwise in English.
- `WEBHOOK` gets JSON with `event_type`, `workspace_id`, `run.run_id`, `job.job_id`, `job.name` and links, as the public documentation describes. Check the documentation page itself while building it, and record it in `docs/compat/api.md`.
- `SLACK` gets one `text`. `&`, `<` and `>` are escaped, so a job's name can't mention a whole channel or hide a link.

### Sending

- **HTTPS only,** and only to public addresses, checked at each connection with `internal/outbound`. `DATAWELL_NOTIFICATION_NETWORKS` opens private networks, for example for a Whisperwell on the same network. Plain HTTP works only there.
- Redirects aren't followed. An answer's body is not kept or shown.
- **Tries:** at once, then after 1 minute, 5 minutes, 30 minutes, 2 hours and 6 hours. Refusals for good (most 4xx answers, or a mail server's 5xx) stop at once.
- **A message can arrive twice** if the connection ends before the answer. It keeps its ID, so a receiver can tell. Losing one would be worse.
- **Someone taken off an email list** gets no message that still waited, unless the job names them itself or another of its lists does.
- One slow place doesn't hold up the others. Several servers on one database don't send the same message at the same time.
- **Limits:** 3 destinations and 50 email addresses for each event of a job, and about 10,000 waiting messages in all. A full queue never makes a job fail: the message is dropped and logged.
- Sent and failed messages are deleted after 7 days.

### Pages

A tab in the administration: the list, a small form to add or change one, a button that sends a test, and the last result for each.

## Out of scope

- Phone notifications, Teams, PagerDuty and other services.
- Settings on jobs (J1), when a run is late (J2), and the job form (J3).

## Steps

1. The operations in `api/operations.json`, the encryption package, the migration, and the five operations.
2. The queue and the sender for webhooks and email.
3. The administration tab, and its texts in every language.
4. `docs/running.md`, `docs/compat/`, `CHANGELOG.md`, and `Closes #29`.

Steps 1 and 2 are one pull request, 3 and 4 another. The migration takes its number when it merges, after C1's.

## Tests that must exist

- For every operation: a stranger, an ordinary person, a service account, an administrator, and an account that was just turned off.
- No answer, log line or history entry contains a webhook's address or password, also after a failed try. The database holds neither in the clear.
- A wrong or changed encryption key gives a clear error and never sends anything.
- Private addresses are refused, also when a name changes where it leads between the check and the connection. Redirects are refused.
- A restart in the middle loses nothing. Two servers don't send the same message at the same time.
- A job's name with `<!channel>`, HTML or line breaks stays plain text in Slack messages and in emails, their subject included.
- `databricks-sdk-go` creates, lists, changes and deletes each of the three types.
