# C3: Browse data

Status: decided under the maintainer's agreement on the way to the first preview. Issue: [#15](https://github.com/occupysaas/datawell/issues/15).

## Intent

Someone who has never seen this data finds a table, understands what is in it and sees who else may use it, without writing SQL.

## Decisions

- **No new operations on the server.** Lists, columns and rights come from the compatible catalog operations (C1, C2). Rows, size and history are SQL statements (Q1). So the page can never show more than programs get, and there are no second access checks to keep right.
- **Who may see samples: whoever may read the table.** A sample is `SELECT * ... LIMIT 100`, run as the person who looks. There is no separate right.
- **Nothing starts an environment by itself.** Columns and rights show at once. The tabs for rows and for size and history have a button, because the first statement takes some seconds to start and uses the server's memory. Once one ran, the others load when they are opened.
- **The page goes from catalogs to schemas to tables,** with the place in the address, as folders do for notebooks. A table opens in the large dialog with an address of its own, `/catalog/open?name=main.shop.orders`.
- **Search is for a part of a table's name in one catalog,** because the operation for it takes one catalog. It starts once a catalog is open.
- **Names go into SQL in backquotes,** with a backquote in a name doubled. The names come from the catalog, never from the address alone: the table is fetched first.
- **The tab for access only shows.** It says who has which right and from where. Those who may not see everyone's rights see their own, and the page says so. Changing them in the app comes later. The permissions API works meanwhile. Spark has no `GRANT` for this catalog.
- **Values are shown as text.** HTML in a table stays text ([rule 2](../../user-code.md)). `NULL` looks different from the text "NULL". Long values are cut off in the view.
- **SQL for a warehouse:** the first one that the person may use, in the order of the list. Choosing one belongs to the SQL page (Q2).
- **If the catalog or running code isn't set up,** the page says that and what an administrator can do, instead of a general error.

## Approaches

- **Reading files directly on the server** would show rows without starting anything. It needs a second reader for Delta, with its own access checks. Not for this.
- **Operations of DataWell's own for samples and size** would hide the SQL. They would do the same with more code.
- **Only what is there already** (chosen).

## Not in this item

Creating, changing and deleting, sharing in the app, charts, and a business glossary.
