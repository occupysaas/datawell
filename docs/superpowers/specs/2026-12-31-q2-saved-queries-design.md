# Q2, the rest: saved queries, export, charts and completion

Status: approved by the maintainer on 2026-12-31. It follows [the first part](2026-12-31-q2-sql-page-design.md) and finishes [Q2](../../paths/q2-sql-editor.md). Issue: [#19](https://github.com/occupysaas/datawell/issues/19).

## Intent

Someone writes a useful query once. They keep it, share it with colleagues who know less SQL, see the result as a chart, and take it along as a file.

## Saved queries

- **A saved query is private until its maker shares it.** Administrators see all of them, as with everything else.
- **Sharing gives the text, never the data.** Whoever runs a shared query does so with their own rights to the tables. `run_as_mode` `OWNER` is refused by name, because it would show people tables that nobody gave them.
- **Four levels,** as for notebooks: `CAN_READ`, `CAN_RUN`, `CAN_EDIT` and `CAN_MANAGE`. The form for sharing offers "can use" (`CAN_RUN`), "can edit" and "can manage". Only those who manage a query share or delete it.
- **Deleted queries go to the trash for 30 days,** where those who manage them can take them back. `lifecycle_state` is then `TRASHED`.
- **The five compatible operations** of `sql/queries`, and permissions through the operation that all objects use. Taking a query out of the trash is DataWell's own operation.
- **`parent_path`** can only be the caller's own folder in the workspace, which is also the default. Queries in other folders can come later.
- **Parameters** are kept and given back, but the page can't fill them in yet. It says so instead of running such a query.
- **Two people who edit at once:** the page saves only over the version that it read. Otherwise it says that someone changed the query, and keeps what was typed.

## Export

- **A CSV file,** made in the browser, with a header, commas and UTF-8.
- **If the page has the whole result, the file has exactly that.** Nothing runs again.
- **If there were more than 1,000 rows,** the query runs again for up to 100,000 rows or 25 MiB. The page says so before, and says if even that wasn't all. A statement that changes a table answers with a row or none, so it is never run again.
- **Text that a spreadsheet would run as a formula** gets a `'` in front: text that begins with `=`, `+`, `-` or `@` and isn't a number. Data from outside can hold such text. The page mentions it.
- **Everyone who can see rows can export them.** They could copy them anyway.

## Charts

- **Bars and lines,** drawn by DataWell as SVG. A library would add a lot for two kinds, and many need styles that the Content-Security-Policy refuses.
- One column for the axis and up to 5 columns with numbers, from the rows that the page shows, at most 1,000. The table stays one tab away, also for screen readers.
- The choice is saved with the query, through DataWell's own operation, because the compatible one has no field for it.

## Completion

- Names of catalogs, schemas, tables and columns that the person may see, and SQL's own words. The names load when they are needed.
- `@codemirror/autocomplete` (MIT), which the editor already brings along.
- Enter takes a suggestion. Tab still moves to the next control.

## Out of scope

- Dashboards (Q3), schedules, alerts, Excel files, and several tabs with queries.

## Steps

Each is a pull request of its own, with its docs and texts.

1. Saved and shared queries: a migration with the kind `queries`, the operations, and the page.
2. Export, then charts.
3. Completion. It closes the issue.

## Tests that must exist

- For every operation: a stranger, each of the four levels, a service account, an administrator, and an account that was just turned off. A stranger can't tell a private query from one that doesn't exist.
- Someone who runs a shared query without rights to its table gets no rows.
- Deleting, taking back, and the end of 30 days.
- Two people who save at once: nothing is lost without a message.
- Export: quotes, line breaks, commas, empty text and null, other alphabets, formulas, negative numbers. A statement that changes a table never runs twice.
- Charts: no rows, null, negative and very large numbers, text in a column of numbers.
