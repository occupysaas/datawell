# B3, first part: a page for notebooks, without running them

Status: approved by the maintainer as part of the way to the first preview. The rest of [B3](../../paths/b3-notebook-editor.md) waits for [B2](../../paths/b2-run-notebooks.md).

## Intent

People can find, read, write and arrange notebooks in the app. The server's side is [B1](2026-12-30-b1-workspace-notebooks-design.md).

## Decisions

- **The editor is CodeMirror 6** (MIT). It colors Python, SQL, Scala and R, works with a keyboard and a screen reader, and is much smaller than the alternatives. Tab moves to the next control instead of indenting, so nobody gets stuck in a cell.
- **It stands in a shadow root.** Elsewhere it adds style elements, which the server's `Content-Security-Policy` refuses. That policy stays as it is ([rule 2](../../user-code.md)).
- **Saved output is shown only as text.** HTML, pictures and scripts are named, but not shown. B2 decides about them.
- **Markdown is read by a small reader of our own** that knows headings, lists, code, bold and italics. It gives text to fixed elements, so HTML in a notebook stays text. Links stay text too.
- **A notebook opens in the large dialog** and has its own address, `/notebooks/open?path=...`.
- **Saving names the version it started from.** If someone else saved meanwhile, nothing is overwritten.
- **People without `CAN_EDIT` get no buttons for changing a notebook.** The page sees this when the server refuses the list of versions. The server checks every save itself.
- **A cell that nobody changed is written back as it was read,** with fields that DataWell doesn't know. Numbers beyond 2^53 in such fields lose their last digits, because browsers read them so.

## Not in this part

Running cells, tables and charts, shortcuts, old versions, moving between folders, sharing, and importing or exporting files in the app.
