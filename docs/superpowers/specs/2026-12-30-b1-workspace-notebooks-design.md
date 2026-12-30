# B1: Folders and notebooks

Status: proposed for whoever builds [B1](../../paths/b1-workspace-notebooks.md). This page is both spec and plan. If the code proves something here wrong, say so on the issue and change this page first.

## Intent

People and programs can keep notebooks in folders, share them, and move them in and out of DataWell without losing a cell. Running them (B2) and the editor (B3) come later.

## Approaches

How versions are kept:

1. **A full copy for each save, in PostgreSQL (picked).** Simple, and any version can be read by itself. Identical content is stored once.
2. **Only the differences.** Less space, but a damaged step loses everything after it.
3. **Git.** Good for sharing with other tools, and B5 adds it. As the base, it makes permissions and single saves harder.

## Decisions

### Folders

| What | DataWell |
|---|---|
| `/` and `/Users` | Always there. Nobody changes them. They list only what the person may see. |
| `/Users/<email>` | Made when that person first uses the workspace. They manage it, and others don't see it. |
| `/Shared` | Everyone can read it. Administrators decide who may change it. This follows the maintainer's rule that people read by default. |
| New things in `/` | Administrators only |
| `/Workspace/...` | The same as without `/Workspace` |
| Names | Up to 255 characters. No `/`, control characters, `.` or `..`. Upper and lower case differ. |

Service accounts get `/Users/<application_id>`.

### Who may do what

- Two kinds in A1's tables: `directories` and `notebooks`, each with `CAN_READ`, `CAN_RUN`, `CAN_EDIT` and `CAN_MANAGE`. Files are of kind `files`, with the same levels.
- **Everything has its folder as parent,** so permissions pass down. The levels need the same names in all three kinds, because `access_rank` matches them by name.
- **Reading** needs `CAN_READ`. **Saving** needs `CAN_EDIT`. **Creating** needs `CAN_EDIT` on the folder. **Deleting, moving and sharing** need `CAN_MANAGE` on the thing. Moving also needs `CAN_EDIT` on the new folder.
- Whoever makes something manages it.
- Something that a person may not see gives the same 404 as something that doesn't exist. A notebook can be shared without its folder: it then opens by its path, but the folder stays hidden. `GET /datawell/1/workspace/shared` lists such things.
- **Check inside the transaction,** after locking the row in `objects`, as `internal/compute` does. Otherwise someone can lose a right while their request waits.

### Notebooks

- **Stored as Jupyter's format, version 4,** because it holds everything that the other format has. Fields that DataWell doesn't know are kept.
- **Its description isn't a permitted source yet.** [CLEAN_ROOM.md](../../../CLEAN_ROOM.md) doesn't list the Jupyter project. Wait for the maintainer's answer before opening its documentation or code. Everything else here can start.
- **Stored as bytes, not `jsonb`.** PostgreSQL's `jsonb` refuses the character U+0000, and loses the order of fields.
- **The source format** has one text file with cells between separator lines, for Python, SQL, Scala and R. The rules come from Databricks' public documentation. Record the pages in `docs/compat/api.md`, in your own words.
- **The language** is the notebook's. A cell in another language starts with `%sql`, `%md` and so on, and is kept as it is.
- **Without losing cells means:** source in and out gives the same text, apart from line endings. Jupyter in and out gives the same cells, IDs, metadata, attachments and outputs. Jupyter to source leaves out outputs, because that format has none.

### Operations

The six in `api/operations.json`: delete, export, get-status, import, list and mkdirs.

| What | DataWell |
|---|---|
| Formats | `SOURCE`, `JUPYTER`, `AUTO` and `RAW`. `DBC`, `HTML` and `R_MARKDOWN` are refused by name. |
| `AUTO` | A notebook if the content is one, otherwise a file. |
| `RAW` | Always a file. |
| No format | `SOURCE`, which needs a `language` for a notebook |
| Largest content | 10 MB after decoding |
| Existing path | `RESOURCE_ALREADY_EXISTS`, unless `overwrite`. Never replaces a folder, or one kind with another. |
| Overwriting | A new version of the same notebook. Its ID and permissions stay. |
| `mkdirs` | Also makes the folders above. An existing folder is fine. |
| Deleting a folder that isn't empty | Needs `recursive`, and `CAN_MANAGE` on the folder. All of it or nothing. |
| `list` | One level only, without paging, as the contract has it |

Moving, renaming and versions aren't in the compatible API. They go under `/datawell/1/` and into `api/openapi.json`.

### Versions

- **Every save that changes something makes a version,** with who and when.
- **Kept:** the last 100, and all from the last 30 days. Administrators can't change that yet.
- **Restoring** makes a new version from an old one, so nothing is lost.
- **A save names the version it started from.** If someone saved meanwhile, the answer is 409 and nothing is overwritten. The compatible import has no such field, so `overwrite` always wins there, and the old content stays as a version.
- **Deleting is final,** with all versions. A bin is a later idea.

### Output

A Jupyter file can hold HTML and scripts. **B1 stores output and gives it back only as JSON or as a download,** never as a page. [Rule 2](../../user-code.md) stays as it is, and B2 decides how output is shown.

### Not in B1

Pages in the app (B3), running (B2), Git (B5), archives of whole folders (I1) and two people typing at once.

## Tables

One migration, with the next free number when it merges:

- `workspace_objects`: ID (a number, for `object_id`), kind, parent, name, language, creator, times, current version. A name is unique in its folder.
- `workspace_versions`: object, number, content hash, who, when.
- `workspace_contents`: hash, bytes. Removed when no version uses it.
- Rows in `object_kinds` and `object_levels`, and `/Shared` with `CAN_READ` for `users`.

Every object also has its row in `objects`, made in the same transaction. Lists use `access_rank` in their `WHERE`.

## Steps

Each is one commit or a few, with its tests.

1. `internal/workspace/notebook`: both formats, with no database. Test with made-up notebooks: empty, one cell, cells in other languages, a separator inside a string, Windows line endings, no final newline, U+0000 and unknown fields. Add a fuzz test for each reader.
2. The migration, folders and `mkdirs`, `list`, `get-status`.
3. `import` and `export`.
4. `delete`, moving and renaming.
5. Versions and restoring.
6. Permissions through A1's operations, and the list of what is shared.
7. The library `databricks-sdk-go` imports, lists, exports and deletes.
8. `docs/compat/`, `CHANGELOG.md`, and `Closes #21`.

## Tests that must exist

- For every operation: a stranger, someone at each level, someone with rights only on the notebook and not its folder, a service account, an administrator, and an account that was just turned off.
- Two saves at the same time, a move while someone saves, and a folder moved into itself.
- A right that is lost while a change waits. `TestLosingARightWhileAChangeWaits` in `internal/server/clusters_test.go` shows how.
