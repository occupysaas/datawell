# A2: Secrets

Status: approved by the maintainer on 2027-01-02. This page is both spec and plan, as for J1 to J3. Item: [A2](../../paths/a2-secrets.md). Issue: [#7](https://github.com/occupysaas/datawell/issues/7).

## Intent

Nobody has to write a password or key into a notebook. It is stored once, encrypted, and code asks for it by name. Who may use it is decided in one place. If it shows up in a result by accident, it is blacked out.

**What it is good for today.** Code in DataWell can't reach the internet or other databases ([Running people's code](../../running-code.md)). So a notebook can't sign in anywhere with a stored password yet. It can use a key to read encrypted columns, or to replace names and email addresses with codes that only the holder of the key can work out again. And notebooks written for Databricks that ask for secrets run without changing those lines.

**Not in this item:** outside secret stores ([#51](https://github.com/occupysaas/datawell/issues/51)), secrets in the catalog, the SQL functions `secret` and `try_secret`, secrets in a cluster's settings, and changing the server's encryption key.

**What would make it a failure:**

- Someone reads a secret that wasn't shared with them, also through a shared cluster, job or notebook.
- A value ends up in the database, a log, the history or a saved notebook in readable form.
- People believe that blacking out stops someone who wants to take the value.

## The daily copy from PostgreSQL

[S3](../../paths/s3-postgresql-copy.md) needs a password too, and promises that people's code never sees it. Everything in this item can be read by code of those who may use it. So S3 keeps its password apart, as the package source already does, with the same encryption. It doesn't appear among these secrets, and no helper returns it. Strictly, S3 doesn't have to wait for this item.

## Approaches

How a value gets to the code:

1. **Python asks the server over the connection that it already has (proposed).** The server starts each Python and knows whose it is. It checks that person's rights at each request and remembers the value, to black it out. No port and no token.
2. **Python calls the API with a token.** It needs a way through the network and a token inside the environment. [Rule 3](../../user-code.md) forbids giving code a person's token.
3. **Values are set when the environment starts.** Simple, but everyone who may use that cluster could read them, and a change needs a restart.

## Decisions

### Groups of secrets

- **Secrets are kept in groups, and access is given for a whole group.** Databricks calls them scopes, and the API does too.
- **Three levels, as documented:** `READ` uses the values and sees the names. `WRITE` also sets and deletes them. `MANAGE` also decides who has access.
- **Administrators and people who may create clusters can make groups.** Databricks lets more people do it. Here most people only read, and without a cluster a secret can't be used.
- **A new group belongs to its maker alone,** or to everyone if they say so, which the page asks twice. Administrators can manage every group.
- **People see only groups that they may use.** Databricks shows the names of all. Here, what isn't shared stays hidden.
- **Limits:** 1,000 groups, 1,000 secrets in each, 128 KiB for a value. Names have up to 128 letters, digits, dashes, underscores, dots and, for groups, `@`. Capitals make no difference.

### Storing

- **Encrypted with `DATAWELL_ENCRYPTION_KEY`,** as the passwords of webhooks are (`internal/sealed`). Each value is tied to its group and name, so that nobody who can change the database can put one in the place of another.
- **Without that key, nothing can be saved,** and the page says what to do. If the key is lost, the values are too. The guide says to keep a copy of it apart from the backups.
- **The page never shows a value again.** It only replaces it. The API returns it to those who may read it, as documented, because their code can read it anyway.
- **The history says who made, changed, shared and deleted what,** never a value. It also has who read which secret, once for each Python session or API request.

### In notebooks and jobs

- **`dbutils.secrets.get(scope, key)`, `getBytes`, `list` and `listScopes`** work in notebooks, and in notebooks and Python files of jobs. The other helpers stay with [B4](../../paths/b4-notebook-helpers.md).
- **The rights are those of the account that the code runs as,** checked at each call. So a job needs a group shared with its account, or with its service account.
- **Only while a cell runs,** and at most 1,000 requests for each cell. What comes from Python is untrusted, as before: the request names a group and a secret, and nothing in it says who asks.
- **A right that is taken away** counts from the next call. What code already read, it keeps until its Python ends. To be certain, change the password itself.
- **`{{secrets/…}}` in a cluster's settings stays refused,** with a message that names the helper instead. Everyone on that cluster could read the value.

### Blacking out

- **The server replaces each value that this Python asked for** with `██████`, before anything is stored or shown: text, tables, errors, HTML and the value that a notebook ends with. It does so until that Python ends.
- **It also finds the value as Base64, as written in a web address and in JSON, and each line of a value with several lines.**
- **Values and lines under 4 characters aren't blacked out,** because that would make results unreadable. The page warns when someone saves one.

**What it can't prevent,** which the guide and the page say plainly:

- Someone who may use a secret can always get it out, for example by printing it backwards. Blacking out helps against accidents. Whoever mustn't know a value mustn't have `READ`.
- It doesn't reach into pictures, into tables and files that code writes, or into another Python that reads them.
- Running a colleague's notebook lets their code use your secrets. The notebook says who changed it last. For jobs, the rule of J1 holds: a change by someone else doesn't run before it is confirmed.

### The page

- **"Secrets" in the menu,** for those who may make groups or use one. It lists the groups, and a group opens in the large dialog with the tabs Secrets and Access.
- **Adding asks for a name and a value.** The value is hidden while typing. Several lines can be pasted.
- **The line of code to use it** can be copied beside each secret.
- **Deleting asks first.** DataWell can't know which notebooks use a secret, and the question says so.

## How it is built

- `internal/secrets` with the 11 documented operations under `/api/2.0/secrets`, and two of our own for the page. Migration `0024_secrets.sql` has the groups, the encrypted values, and the three levels in the tables that other permissions use.
- `internal/runner/notebook.py` gets one more message in each direction, and `internal/notebooks` answers it and remembers what to black out.
- `web/src/secrets`, with the dialogs, tabs and sharing that exist.
- No new library.

### Steps of the work

One pull request for each, with tests. Those marked * get a second review.

1. * Storing, the API, rights and history.
2. * The helpers in notebooks and jobs, and blacking out.
3. The page and the guide. It closes #7.

## Proof

- Each operation with a stranger, each of the three levels, an administrator and a service account.
- The official Python client does all 11 operations.
- The database, the logs, the history and a saved notebook are searched for a known value and have none.
- A value moved to another name or group in the database doesn't open.
- Two people share a cluster and a notebook: each gets only their own secrets.
- A job as a service account, with and without the right.
- A right taken away during a session, and an account turned off.
- A value cut in two by the output, as Base64, in an error, in a table, in HTML, over several lines, and in the value a notebook ends with.
- A made-up Python that sends wrong, huge or endless requests.
- The pages with the keyboard only, in light and dark, as wide as a phone, and from right to left.
