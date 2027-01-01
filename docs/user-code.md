# Rules for running people's code

DataWell runs code that people write. These rules hold for every item. Changing one needs the maintainer's agreement. [Running people's code](running-code.md) says how to turn it on.

1. **The server never runs people's code and never gets access to Docker.** A separate runner starts environments (K1). A hole in the web server must not become control of the machine.
2. **Output never runs as part of the app.** Whatever a notebook or job writes, such as HTML, scripts and SVG, is not served from DataWell's own address in a way that a browser runs. Otherwise a shared notebook could act as whoever opens it. The server's `Content-Security-Policy` stays as strict as it is. B2 designs a separate place for output.
3. **Code never gets a person's session or API token.** It gets a key that ends soon and allows only what that run may do (A1 and K1).
4. **Code can't reach the database or the server's settings.** In `compose.yaml`, only the server is on the `database` network. Environments go on a network of their own. The server's passwords are never passed to them.

## What holds today

| Rule | Checked by |
|---|---|
| 1 | Review: only `runner` in `deploy/engines/compose.yaml` has Docker's socket. `internal/runner/runner_test.go` checks what it refuses. |
| 2 | `internal/server/server_test.go` checks the header on every kind of answer. |
| 2 | `web/src/notebooks/html.test.ts` checks that HTML from a cell becomes plain data, and that pictures are measured before they are opened. `web/e2e/notebooks.spec.ts` checks that the browser reports nothing that the header refused. |
| 3 | Notebook sessions and job tasks get the key for their account's tables, which ends after about an hour. `internal/notebooks/python_test.go` checks that results show it blacked out. |
| 3 | Review. API tokens act with everything their owner may do, also changing accounts if that is an administrator, so never hand one to a run. |
| 1 | The program that fetches Python packages has the internet through a gateway, but no Docker, data or people's code. `deploy/engines/packages/check.sh` checks where it can connect. |
| 1 | An environment sees only its own folder of the packages, and can't write to it. The runner makes the folder and removes it. `deploy/engines/isolation/check.sh` tries to get around that. |
| 4 | `deploy/engines/isolation/check.sh` tries to break out of two environments, with and without gVisor. `scripts/smoke-compose.sh` tries to reach the database from another network. `deploy/engines/check.sh` tries the same for the catalog's database, from inside Spark. |
