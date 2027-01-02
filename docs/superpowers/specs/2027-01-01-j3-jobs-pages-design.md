# J3: Job pages

Status: approved by the maintainer on 2027-01-01. This page is both spec and plan, as for J1 and J2. Item: [J3](../../paths/j3-jobs-pages.md). Issue: [#28](https://github.com/occupysaas/datawell/issues/28).

## Intent

Someone who doesn't write programs makes a job in the browser, sees whether it ran last night, and finds out within a minute why it didn't. Until now only programs can do that.

**Not in this item:** cost reports, job pages made for a phone beyond being readable there, comparing two runs, and editing a job as JSON.

**What would make it a failure:**

- Saving in the form quietly drops a setting that a program made and the form doesn't show.
- Someone confirms a colleague's changed notebook without noticing it.
- Someone shares a job and doesn't know that this shows its results.
- A failed run says only "failed".

## Approaches

How to draw the steps and the order between them:

1. **Our own drawing in SVG (proposed).** The steps stand in columns, from left to right, by how many others come before them. 100 steps at most, and the charts of the SQL page are made like this. Nothing to install, and the strict rules for scripts and styles stay.
2. **A library for diagrams.** It can also drag steps around. Those that do it well are large, set styles inside elements, which our rules for pages forbid, or place things in ways a screen reader can't follow.
3. **A list only.** Simple, and enough for two steps. With ten, nobody sees what waits for what.

There is a list beside the drawing in any case. It has everything that the drawing shows, for small screens and screen readers.

## Decisions

### The list of jobs

- `/jobs` shows the jobs that someone may see: name, when it starts next, how the last run ended, and whose access it uses. Search by name, 100 to a page.
- A job that needs someone says so here: its account was turned off, a notebook was changed by someone else, or its schedule doesn't work any more.
- **Start** is in the list, for those who may.

### One job

It opens as the large dialog over the list, with an address of its own, and tabs:

| Tab | What it has |
|---|---|
| Runs | The runs, newest first, with how they started, how long they took and how they ended |
| Steps | The drawing and the list. A step opens in a small dialog |
| Settings | Schedule, messages, limits, parameters, whose access |
| Access | Who may see, start and manage it |

```text
Nightly sales                                   [Start]  [Pause]   X
Starts next: tomorrow, 2:00 (Europe/Berlin) · uses Ada's access
 Runs | Steps | Settings | Access
 ------------------------------------------------------------
 Today, 2:00      schedule   4 min   Failed at "load"     [Open]
 Yesterday, 2:00  schedule   3 min   Succeeded            [Open]
```

### Making one

- **A small dialog asks for three things:** a name, what to run first (a notebook, Python file, SQL file or saved query, found by typing its name), and when (only by hand, every day, week or month, or every so many hours). More steps and settings come afterwards, in the job.
- **The maker's own address is filled in for failures,** visible and easy to remove, as N1 decided.
- **A notebook has "Run on a schedule",** which opens the same dialog with the notebook chosen.
- **The time zone is that of the browser,** shown and changeable. Before saving, the dialog shows the next times that would come out.
- **A schedule that the simple choices can't express** stays as the expression that it is, with the next times below it. Anyone can also choose to write one.

### Changing one

- **The form sends only what someone changed,** and keeps everything that it doesn't show. What it doesn't show is named in the Settings tab.
- **If someone else saved the job meanwhile,** saving is refused and says so. Nothing is overwritten.
- **Only the job's owner changes what it does,** as J1 decided. Others who manage it see those parts without buttons, with the reason and "Take over".
- **Taking over** lists all steps first, and says that the job uses the access of whoever takes it over from then on, and that runs in progress stop.
- **When someone else changed a notebook, file or query of the job,** the job says which one, who and when, and offers to open it. "Confirm" is for whoever may, and names the version that they see. If there is a newer one by then, it is refused. Saving something else in the job never confirms such a change by the way.
- **Deleting** asks first, and says that the runs and their results go too.

### Sharing

It works like sharing a query. Above it stands that everyone who can see the job also sees the results of its runs, including rows that they may not read otherwise. Sharing with a group of everyone asks once more.

### One run

- **The reason is on top:** which step failed, its message, and what to do about it where DataWell knows it, such as "Ada has to confirm the notebook".
- The same drawing, with the state of each step. A step shows its output as a notebook does: text, tables and pictures, for each try. Nothing in it runs as part of the page.
- **Cancel** and **Repair** for those who may. Repair says which steps it runs again.
- Which messages were sent, and which weren't.
- It refreshes by itself while the run goes on.
- **Links in emails and webhooks lead here** if the site's address is set. Whoever may not see the job gets the same page as for one that doesn't exist.

### How long runs are kept

**60 days stays the usual time. Administrators can choose from 7 to 365 days** in the administration. A shorter time deletes older runs within an hour, so the page says from which day before saving. The limit of 500 MiB for one job stays.

## How it is built

- `web/src/jobs`, with the parts that exist: dialogs, tabs, pager, search, output of notebooks, and sharing. `ShareDialog` becomes one that serves both queries and jobs.
- **The pages use the compatible operations** where these fit. New ones of our own, each with the rights of J1:
  - the list with the last run, the next start and what needs someone,
  - what someone may do with a job, and which of its notebooks, files and queries were changed by others,
  - saving with the state that the form was opened with, through the same code as `jobs/update` and `jobs/reset`,
  - confirming one thing at one version,
  - the next times of a schedule that isn't saved yet,
  - the output of a step, cell by cell, in pages,
  - and the days that runs are kept.
- Output stays in the same shape as for notebooks, so the same code shows it. Cells in HTML go through the same filter.
- Times and lengths use the reader's language. All text goes into the language files with notes for translators.
- No new library.

### Steps of the work

One pull request for each, with tests. Those marked * get a second review.

1. * The operations of our own.
2. The list, a job with its runs, one run, and the drawing.
3. * Making, changing, taking over, confirming, sharing, deleting.
4. The days that runs are kept, links in messages, "Run on a schedule" in notebooks, the guide and a screenshot for the README. It closes #28.

## Proof

- Every new operation with a stranger, a viewer, a starter, a manager, the owner, an administrator, and for a service account.
- A job with every setting that the API knows is opened and its name changed in the browser. All else is the same afterwards.
- A manager saves the messages of a job whose notebook someone changed: it isn't confirmed by that.
- Two people save the same job: the second is told, and nothing is lost.
- Each simple schedule gives the expression it should, and comes back from it as the same choice.
- The drawing with one step, 100 steps, and steps that cross. The list says the same.
- In the browser, in light and dark, with the keyboard only, at the width of a phone, and in a language that is written from right to left: make a job, see it fail, mend it, repair it.
- Output with scripts, frames and links in it does nothing.
