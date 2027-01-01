# B2: Run notebooks

Status: approved by the maintainer in conversation (2026-12-31). This page is both spec and plan, as for K1 and K3. Item: [B2](../../paths/b2-run-notebooks.md). Issue: [#22](https://github.com/occupysaas/datawell/issues/22).

## Intent

Someone opens a notebook, runs a cell with Python or SQL, and sees the result below it while it comes. What one cell makes, the next one can use. The code runs with that person's rights to tables, in an environment of their own, and can't act as anyone in the app.

## Approaches

What runs the cells:

1. **A small program of our own (proposed).** One file of Python, started in the person's environment, that runs one cell after another and reports what comes out. It needs nothing that isn't in the image, and every line that stands next to people's code is ours to read. We have to write what Jupyter has already: interrupting, pictures, error messages.
2. **Jupyter's own engine (`ipykernel`).** It has all of that. It also brings a message library with open ports, and some 20 more packages to keep safe. Part of that library has a licence (MPL-2.0) that our list for shipped packages doesn't have. [CLEAN_ROOM.md](../../../CLEAN_ROOM.md) permits only Jupyter's file format, so this would need new permission.
3. **A new Python for each cell.** Simplest, but variables are gone after each cell. That isn't a notebook.

If 1 turns out to miss too much, 2 can replace it later: only the program in the environment would change.

## Decisions

### Who may run what

- **Running needs two rights:** `CAN_RUN` on the notebook, and a cluster whose code runs as that person. So it is for administrators and those who got the right to create environments, or for whom an administrator made one. Everyone else reads. That is the maintainer's rule that people read by default.
- **The server checks the cluster itself:** it isn't the hidden one behind a SQL warehouse, the person may attach to it, and its code runs as them now. Otherwise someone who may only use SQL could run Python.
- **The code runs as whoever runs it,** never as the notebook's author. So each person has a session of their own, also in a shared notebook. Variables aren't shared.
- **The page sends the text of the cell** as it stands there, also if it isn't saved. Someone with `CAN_RUN` may change it for themselves but not save it. They could copy it anyway.
- **Turning off an account, losing a right or stopping the cluster** ends the session. This is checked every 10 seconds, also while no cell runs. Code can leave a program behind that hides from this. So what has to be certain doesn't depend on Python: an account that is turned off, or a cluster that gets another person, ends the whole environment, as today. In the other cases, a hidden program still has only its own person's rights, for as long as its key lasts, and it goes when the cluster stops. Restarting the cluster is the certain way, and the page offers it.

### The session

- **A session is one Python for one person, one notebook and one cluster.** It starts with the first cell and keeps variables until it is restarted, the cluster stops or DataWell itself restarts. The page says so when that happened, and never starts cells again by itself.
- **The runner starts it,** through a new operation that takes an environment and the name of a folder with packages, and nothing else. The program is part of the runner, as `relay.py` is. The server can't name a program or an option. So [rule 1](../../user-code.md) stays as it is.
- **The program and the server talk over that one connection,** in lines of JSON. No port is opened. The program keeps the connection apart from ordinary output, so that `print`, and what other programs write, arrive as text.
- **Whatever comes from there is untrusted,** because people's code runs in the same Python and could write anything. The server limits the length of each line and the number and size of results, knows only a fixed list of kinds, and takes nothing from it that decides about rights.
- **One server process holds the connection.** What is to run, and what came out, is in the database, so that any server process can answer the page, and closing the browser stops nothing.
- **Cells run one after another.** "Run all" puts them in a queue. If one fails, the rest of the queue is dropped.
- **Interrupting** ends the cell and what it runs in Spark, and keeps variables. If nothing happened after 10 seconds, the page offers to restart.
- **Limits:** the server's time for one run ([K2](2026-12-30-k2-limits-idle-design.md)) counts for each cell. A cluster that runs no cell counts as idle, also if a session is open or a program was left behind. So each cell and each `%pip` calls `compute.Use` for itself, and a session belongs to the one environment that this names. At most 10 sessions for one cluster.

### Python and SQL

- **Both use one Spark session,** so a temporary view from Python works in SQL. `spark` is there from the start. The result of the last SQL cell is in `_sqldf`, as Databricks' documentation describes.
- **The last expression of a cell is shown,** also without `print`. `display()` shows a table or a picture at any place.
- **Tables** come from Spark, pandas and SQL as rows, at most 1,000, and say when there are more.
- **Pictures from matplotlib** appear after the cell, if the package is installed.
- **The key for tables** is the one that SQL uses (C2). It lasts about an hour. The session gets a new one before each cell, and a cell that runs longer gets one while it runs, if the third proof below holds. Without a cell there is no new one. Spark's catalog keeps the key that it began with, as the third trial showed. So the image has a small class of ours, `KeyFile`, which Unity Catalog's connector allows for: it reads the key from a file each time. The program in the environment writes that file, in memory and readable only by the environment's own user, and deletes it at the end. A new key doesn't disturb a query that runs. Whether one single query can use tables for longer than its first key lasts isn't tested, so the guide names that as a limit. DataWell never stores the key outside the environment or writes it to a log. Code can read it, because Spark needs it there. If it appears in a result as it is, as in an error message, the server blacks it out. That helps against accidents, not against someone who wants to get it out (see below).
- **Scala, R, `%sh`, `%run`, `%fs` and `dbutils`** are refused by name. The last three belong to [B4](../../paths/b4-notebook-helpers.md).

### Packages

- **`%pip install pandas` works, if it is alone in its cell.** DataWell reads the line, never Python. It asks K3 for the packages, and puts them in before anything else runs. Options, addresses and files are refused.
- **The list belongs to one person's session.** Running a `%pip` cell changes nothing for others, whether the cell is saved or not. The notebook carries its packages only as text, in its `%pip` cells, and changing those needs `CAN_EDIT`. The same names give the same exact versions, as K3 decided. Below the cell stand the exact versions and licences.
- **Together with the cluster's packages:** both are worked out as one list. If they contradict each other, the cell fails and says which.
- **If code ran already,** the packages are prepared, and the cell says that Python has to restart. It never restarts by itself. After a restart, the session still has them.
- **Two notebooks can use different versions at once,** also in functions that Spark runs on rows. K3 tried that without gVisor. Step 3 adds a test for both.

### What the page shows

The app's `Content-Security-Policy` and [rule 2](../../user-code.md) stay as they are. Output is data, and the page builds what it shows from it.

| Output | Shown |
|---|---|
| Text, errors | As text, with the colours of a terminal left out |
| Rows of a table | In the app's own table |
| PNG and JPEG | As a picture, up to 5 MiB and 20 million points, which is read from its first bytes before it is opened. The page decodes it and paints it itself. So it has no address, and the policy needs no change. |
| HTML | Cleaned: only tables, headings, lists, paragraphs and simple emphasis. The browser reads it without running or loading anything, and the page builds new elements from a fixed list. Attributes are dropped, apart from the width of table cells. |
| Scripts, SVG, forms, links, frames, widgets | Not shown. The page names what was left out. |

- **Interactive charts, such as those of Plotly, don't work yet.** They are programs, and need an address of their own to be safe. That changes rule 2, so it would be an item of its own, with the maintainer's agreement. Charts from a table's rows come with [B3](../../paths/b3-notebook-editor.md).
- **The same rules count for output that is saved in the file,** also in one that someone imported.
- **Limits:** 1 MiB of text and 8 MiB in all for one cell. What comes after that is dropped, and the page says so.

### Who sees results

- **A result is seen only by whoever ran the cell.** It can hold rows that were shared with that person only. Administrators don't see it either. This is the rule that SQL has.
- **Saving a notebook leaves new results out, unless the person chooses "with results".** Then everyone who can read the notebook sees them, and the page says so at that place. It needs `CAN_EDIT`, as every save.
- **New results stand apart from the file,** in the page and in the database, with the person, the run, the cell and its exact text. Only "with results" puts them into the file, and only those whose cell still has that text. While the page is open, it knows each cell. After opening it again, the cell's ID in the file counts. If a file has no such IDs, or one twice, results from before aren't put into it, and the page says so.
- **Results that were in the file already stay** until someone saves a changed text of their cell. Then they go, because they no longer belong to it. Today they stay, so the page changes there.
- **Until then they are kept in the database** for 7 days after the session ended, at most 50 MiB for one person, the newest first.

## In the app

The page from [B3's first part](2026-12-30-b3-notebooks-page-design.md) gets what is needed to run: a choice of cluster if there are several, run a cell, run all, interrupt, restart, and results. Keyboard shortcuts and charts stay in B3.

## What this doesn't protect from

- **Running a colleague's notebook runs their code with your rights.** It can change the tables that you may change. So `CAN_EDIT` on a shared notebook is a matter of trust. The guide says so, and the page shows who changed the notebook last.
- **A colleague who may edit a notebook can write code that takes what you may see,** once you run it: into a table, or into a result that you then share. With it can go your key, which opens your tables from another environment for up to an hour. Nothing in a notebook can prevent that, because the code is you. So results are never shared by themselves.
- **Code of one person can disturb their other notebooks** in the same cluster. They share its memory and its system user.
- **DataWell's restart ends running cells,** as it does for SQL.

## For J1

`internal/notebooks` offers jobs the same: a session that isn't tied to a page, a version of a notebook, all of its cells, and the results. Jobs add who it runs as, retries and parameters.

## To prove first

If one fails, this page changes before anything is built on it.

1. Interrupting stops a Python loop, a waiting Spark action and a SQL cell, and keeps variables, with and without gVisor.
2. Output arrives while the cell runs, also from programs that Python starts, and ending the connection ends the program with everything that it started in the ordinary way.
3. A session can change its key for tables without losing temporary views, and a long query goes on with it. If not, a cell can use tables for about an hour, and the page and the guide say so.

## Steps

Each is a pull request of its own.

1. The three proofs, and the program in the environment with its tests, without DataWell.
2. The runner's operation, with break-out tests. A second review by someone who didn't build it.
3. `internal/notebooks`: a migration, sessions, cells, limits and `%pip`. The same second review.
4. The page: running, results and cleaned HTML, in all complete languages. The same second review for the cleaning.
5. The guide, `docs/user-code.md`, `docs/compat/`, the sample notebook in the preview and the changelog. It closes this issue and K3's.

## Tests that must exist

- A stranger, someone with `CAN_READ`, with `CAN_RUN` but no cluster, an administrator without the cluster's person, and an account that is turned off while a cell runs.
- Nobody else can read a result, its picture or its error, also by guessing its number.
- A program that writes wrong, huge or endless messages, or claims to be another cell.
- HTML with scripts, handlers, styles, links, nested tables, broken tags and a million elements: nothing runs, nothing is loaded, and the page stays usable.
- Someone who may only use SQL, with the number of their hidden cluster: refused.
- A cell that starts a program: it ends with a restart. One that hides from that gets no new key, doesn't keep the cluster from stopping, and is gone when the account is turned off.
- An ordinary save after running a cell, moving it or changing it: no new result is in the file.
- Two people save the same notebook after running it.
- `%pip` with an option, an address, two lines and other code in the cell.
- DataWell itself writes the key for tables into no log and no table of its database, and an error that quotes it shows it blacked out.
- Two cells with the same text and different results, after opening the notebook again: none gets the other's.
- A picture with a wrong header, or one that is tiny as a file and huge when opened.

## Out of scope

Scala and R, helpers (B4), charts and shortcuts (B3), interactive widgets, two people in one session, and Databricks' API for running single commands, which belongs to [P2](../../paths/p2-rest-of-api.md).
