# Comparing with Databricks

[The compatible API](api.md) says which operations DataWell will have.

`compat/compare` sends small, documented requests to a workspace and writes down how it answers. Run it against a free Databricks account and later against DataWell, and it lists the differences.

Read [the observation rules](../../CLEAN_ROOM.md#behavior-observation) first. An agent runs this against an account only when its person asks for that in the same session.

## Record a workspace

You need a free account of your own and an access token from its settings. Put the token in the environment and nowhere else:

```bash
read -rs COMPARE_TOKEN && export COMPARE_TOKEN
export COMPARE_URL=https://your-workspace-address
go run ./compat/compare record -name databricks-free -may-use-this-account \
  -out docs/compat/observations/databricks-free.json
```

`-case jobs` runs one case only, and `list` shows all of them. The `jobs` case starts notebook runs. The `sql-statement` case starts a SQL warehouse. Both can use some of a free account's quota.

Compare two recordings:

```bash
go run ./compat/compare diff docs/compat/observations/databricks-free.json datawell.json
```

It ends with 0 if they are alike, 1 if they differ, and 2 if something went wrong.

## What it writes down

The status, the kind of answer, `error_code`, and the names and types of the fields. It writes a value only where a case asks for that field, and only if the value has nothing private in it.

It never writes the token, the address, your name, ids or messages. If one of them still got into a recording, it writes no file. It can't know everything that is private, though: **read a recording before you share it.** Names that people chose can appear as field names, for example in tags.

## What it does to the account

- It makes things under a random name that starts with `datawell_compare_`, and removes them at the end, also after an error or Ctrl+C. If that fails, it says which name to look for.
- It sends at most one request a second, and stops when the workspace asks for fewer.
- It calls only paths under `/api/` of that one address and doesn't follow redirects.

## Add a case

A case is a file in `compat/compare/cases/`. Take its operations from [a permitted source](../../CLEAN_ROOM.md#permitted-sources), and name that source.

```json
{
  "name": "make a folder",
  "call": "POST /api/2.0/workspace/mkdirs",
  "body": {"path": "/Users/{{me}}/{{run}}"},
  "undo": {"call": "POST /api/2.0/workspace/delete", "body": {"path": "/Users/{{me}}/{{run}}"}}
}
```

- `{{run}}` is the random name and `{{me}}` your sign-in name. `save` remembers part of an answer for later steps: `"save": {"job": "job_id"}` gives `{{job}}`, or `"{{#job}}"` where a number is needed.
- `keep` lists fields whose value matters, such as a state or a default.
- A `POST` needs `undo`, or `"readOnly": true` if it makes nothing new.
- Change and delete only what the case made.
