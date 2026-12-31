# Q2, first part: write a query and see its result

Status: decided under the maintainer's agreement on the way to the first preview. The rest of [Q2](../../paths/q2-sql-editor.md) stays open: completion, saved and shared queries, charts and export. Issue: [#19](https://github.com/occupysaas/datawell/issues/19).

## Intent

Someone who knows a little SQL writes a query, runs it and reads the result. They always know whether it still runs, and can stop it.

## Decisions

- **It uses the compatible operations for SQL (Q1), with nothing new on the server.** So it can do exactly what the person may do, also change tables if they have the right.
- **At most 1,000 rows are shown,** 100 to a page. The page says so if there were more. This is the brief's open decision for the view. Export gets its own limit when it is built.
- **One statement at a time.** Spark takes one, and with several it would be unclear whose result is shown.
- **Ctrl+Enter or Cmd+Enter runs it.** Tab still moves to the next control, as in notebooks.
- **Stopping, or leaving the page, cancels the statement.** Nothing keeps running that nobody sees.
- **The text stays in this browser tab until it is closed,** apart for each account. Nothing is saved on the server yet.
- **The warehouse can be chosen if there is more than one.** Otherwise there is nothing to choose, and the page doesn't mention it.
- **The page says when an environment is starting,** because the first query takes some seconds longer.
- **Results are text in a table,** as in the catalog. Errors from Spark are shown as Spark says them.
