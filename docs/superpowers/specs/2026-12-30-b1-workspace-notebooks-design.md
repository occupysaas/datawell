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
| `/` and `/Users` | Always there, and not objects: they have no row in `objects`, so no permissions that would pass down. Everyone may list them and sees only what they may. Nobody can share, move or delete them. |
| `/Users/<email>` | Made when that person first uses the workspace. They manage it. Others don't see it, except administrators, who see everything. |
| `/Shared` | Everyone can read it. Only administrators change its permissions, and everyone always keeps `CAN_READ`. Nobody can move or delete it. This follows the maintainer's rule that people read by default. |
| New things in `/` | Administrators only |
| `/Workspace/...` | The same as without `/Workspace`. Nothing in `/` can have that name. |
| Names | Up to 255 characters. Not empty. No `/`, control characters, `.` or `..`. A `/` at the end of a path is ignored, two in a row are refused. Upper and lower case differ. |

Service accounts get `/Users/<application_id>`.

### Who may do what

- Two kinds in A1's tables: `directories` and `notebooks`, each with `CAN_READ`, `CAN_RUN`, `CAN_EDIT` and `CAN_MANAGE`.
- **Everything has its folder as parent,** so permissions pass down. The levels need the same names in both kinds, because `access_rank` matches them by name.
- **Reading** needs `CAN_READ`. **Saving** needs `CAN_EDIT`. **Creating** needs `CAN_EDIT` on the folder. **Deleting, moving and sharing** need `CAN_MANAGE` on the thing. Moving also needs `CAN_EDIT` on the new folder.
- Whoever makes something manages it at first. Others who manage it can take that away. Administrators can always repair it.
- **Whoever manages a shared notebook sees who else can open it,** also through a folder above. If they may not see that folder, A1's answer leaves out which one it is. That is a small change in `internal/access`.
- Something that a person may not see gives the same 404 as something that doesn't exist. A notebook can be shared without its folder: it then opens by its path, but the folder stays hidden. `GET /datawell/1/workspace/shared` lists such things with their whole path, so it shows the names of the hidden folders above them.
- **Hidden folders on the way:** a notebook that the person may open is found by its path all the same. Everything else below a folder that they may not see gives 404, before anything is said about what exists there. That includes listing it, `mkdirs` and new imports.
- **Moving** changes the parent in `workspace_objects` and in `objects` together. It checks for loops.
- **One lock for the workspace,** because rights come from every folder above. Moving, deleting and changing permissions of folders or notebooks take it alone. Creating and saving share it. Each checks rights after it has the lock. Reading takes no lock, but checks rights and reads in one `REPEATABLE READ` transaction, so it never mixes two moments. A1's operation for permissions has to take it too, for these two kinds.

### Notebooks

- **Stored as Jupyter's format, version 4,** because it holds everything that the other format has. Fields that DataWell doesn't know are kept.
- **Its description** is Jupyter's own, [nbformat](https://github.com/jupyter/nbformat), which [CLEAN_ROOM.md](../../../CLEAN_ROOM.md) permits. Other Jupyter projects aren't permitted.
- **Stored as bytes, not `jsonb`.** PostgreSQL's `jsonb` refuses the character U+0000, and loses the order of fields.
- **The source format** has one text file with cells between separator lines, for Python, SQL, Scala and R. The rules come from Databricks' public documentation. Record the pages in `docs/compat/api.md`, in your own words.
- **The language** belongs to each version. A cell in another language starts with `%sql`, `%md` and so on, and is kept as it is.
- **Without losing cells means:**

| From | To | Result |
|---|---|---|
| Source | Source | The same text, apart from line endings and spaces at the end of separator and `MAGIC` lines. A file without the header gets one. |
| Jupyter | Jupyter | The same cells, IDs, metadata, attachments and outputs |
| Source | Jupyter | The same cells |
| Jupyter | Source | The same cells without outputs, which the format doesn't have |
| Jupyter with raw cells, attachments, or a line in a cell that looks like a separator | Source | Refused, with the number of the cell, because something would be lost |

### Operations

The six in `api/operations.json`: delete, export, get-status, import, list and mkdirs.

| What | DataWell |
|---|---|
| Formats | `SOURCE`, `JUPYTER` and `AUTO`. The others are refused by name. |
| `AUTO` | Jupyter if it is JSON with `nbformat` 4. Source if the first line is that format's header, which also gives the language. Otherwise refused. When exporting, `AUTO` is `SOURCE`. |
| `notebooks_modified_after` | Milliseconds. Shows notebooks changed at that time or later. Folders are always shown. |
| No format | `SOURCE`, which needs a `language` for a notebook |
| Largest content | 10 MiB after decoding. `httpapi.Read` stops at 1 MiB, so importing and saving get a higher limit of 15 MiB. Nothing else does. |
| Existing path | `RESOURCE_ALREADY_EXISTS`, unless `overwrite`. Never replaces a folder. |
| Overwriting | A new version of the same notebook. Its ID and permissions stay. |
| `mkdirs` | Also makes the folders above. An existing folder is fine. |
| Deleting a folder that isn't empty | Needs `recursive`, and `CAN_MANAGE` on the folder. All of it or nothing. |
| `list` | One level only, without paging, as the contract has it |

Moving, renaming and versions aren't in the compatible API. They go under `/datawell/1/` and into `api/openapi.json`.

### Versions

- **Every save that changes something makes a version,** with who and when.
- **Kept:** the last 100, and all from the last 30 days. Administrators can't change that yet.
- **Seeing old versions needs `CAN_EDIT`,** because they can hold something that was removed before sharing.
- **Restoring** makes a new version from an old one, with its language, so nothing is lost. It needs `CAN_EDIT` and names the current version, like a save.
- **A save names the version it started from.** If someone saved meanwhile, the answer is 409 and nothing is overwritten. The compatible import has no such field, so `overwrite` always wins there, and the old content stays as a version.
- **Deleting is final,** with all versions. A bin is a later idea.

### Output

A Jupyter file can hold HTML and scripts. **B1 stores output and gives it back only as JSON or as a download,** never as a page. [Rule 2](../../user-code.md) stays as it is, and B2 decides how output is shown.

### Not in B1

Pages in the app (B3), running (B2), Git (B5), archives of whole folders (I1), ordinary files (the brief doesn't have them, so ask on the issue first) and two people typing at once.

## Tables

One migration, with the next free number when it merges:

- `workspace_objects`: ID (a number, for `object_id`), kind, parent, name, creator, times, current version. A name is unique in its folder.
- `workspace_versions`: object, number, language, content hash, who, when.
- `workspace_contents`: hash, bytes. Removed when no version uses it.
- Rows in `object_kinds` and `object_levels`, and `/Shared` with `CAN_READ` for the group whose `built_in` is `everyone`.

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
