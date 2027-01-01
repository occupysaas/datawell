# Changelog

## Unreleased

- Send email and webhook messages about jobs and their steps. Check delivery from the run with the DataWell API.
- Retry failed tasks, set job and task time limits and repair finished runs while keeping earlier output.
- Run Python files and SQL in jobs, pin packages per task, export notebook results as HTML and submit one-off runs.
- Start, watch and cancel notebook jobs over the compatible API. Everyone who can view the job can read its results.
- Import Python and SQL files through the workspace API and read them in the app.
- Run notebooks in Python and SQL: one cell or all, stop, and restart Python. Tables, text, errors and pictures appear below each cell, and only you see them until you save the notebook with results. The preview has an example notebook.
- Install packages for one notebook with `%pip install`, and see their exact versions and licences.
- When a cell's text changes, its saved output goes, because it no longer belongs to it.
- Install Python packages from PyPI or a source of your own over the compatible API, each environment with its own versions. Administrators decide where they come from and which are allowed. Off until it is turned on.
- Environments have Python 3.13 instead of 3.10, which no longer gets fixes and which Spark 4.3 doesn't support. Python functions work in Spark.
- Get suggestions while writing SQL: the names of catalogs, schemas, tables and columns that you may see.
- Stop sharing a query, take people out of a group or delete tokens of a service account quickly, one after the other. A click during another removal did nothing. Dialogs now stay open until their action has ended, for the same reason.
- Draw the result of a query as bars or lines, and keep the chart with a saved query.
- Download the result of a query as a CSV file, with up to 100,000 rows or 25 MiB.
- Save SQL queries, share them with people and groups, and take deleted ones back within 30 days. Sharing gives the text of a query, never the data.
- Add the places for messages about jobs in the administration, send a test message to each, and see whether the last message arrived.
- Run a query right after a restart. Within two minutes of the first one it failed, and said that the warehouse ended by itself.

## 0.1.0-rc.1

The first preview: browse tables and run SQL on made-up data. **It is not ready for production.** Notebooks can't be run yet, and there are no jobs.

- Start all of it with one script, with the tables of a made-up bike shop.
- Sign in with a password or an OpenID Connect provider, and manage people and groups.
- Give groups rights, and add service accounts for programs, with tokens that end. The compatible API can do the same.
- Start and stop environments for people's code over the compatible API, where the runner is set up. Off by default. Unused ones stop after an hour, and when the server is full, new ones wait their turn.
- Organize folders and notebooks (Databricks `SOURCE` and Jupyter nbformat v4 formats) with hierarchical permissions, full-copy version history, and restore over the compatible and native APIs.
- Connect DataWell to Unity Catalog over the compatible API for catalogs, schemas, tables, metastores and temporary table credentials (C1), with DataWell signing identity tokens and answering the catalog's permission questions. Off by default.
- Share catalogs, schemas and tables with people and groups over the compatible API. It counts at once for the API and for Spark.
- Write a query in the app, run it, see up to 1,000 rows of its result, and stop it.
- Browse the catalog: find tables, and see their columns, sample rows, size, history and who has access.
- Run SQL over the compatible API, as the person who asks and with their rights to tables. Each person has an environment of their own behind a shared warehouse. Off until running code is turned on.
- Set up places for messages about jobs over the compatible API: email addresses, Slack-compatible webhooks and other webhooks. Jobs, which will use them, aren't there yet.
- Browse folders, and read and edit notebooks in the app. They can't be run yet.
