# Code from sibling projects

DataWell's foundation comes from Gidora, by way of Whisperwell. Both belong to the same owner and have the same licence (Apache 2.0). It was copied once and changed. There is no shared library.

- `occupysaas/whisperwell` at `55315fd3db4454e80519c83433e5f7bcf885102c`, which was copied from
- `occupysaas/gidora` at `761cc5bc9863c8d383eccb28ec3ac216fa83b85d`.

Nothing that Whisperwell took from Zulip is here.

**When you fix a bug in one of these parts, look whether the others have it,** and say so in the pull request. Servidora, Sophidora and SereneHR share the older parts too.

| Here | In Whisperwell | In Gidora |
|---|---|---|
| `api/` | the same | the same |
| `internal/store`, `internal/httpapi`, `internal/audit` | the same | the same |
| `internal/outbound`, `internal/s3`, `internal/mail` | the same | the same |
| `internal/auth` | the same | the same |
| `internal/files` | the same | `internal/attachments` |
| `internal/people` | the same | `internal/users` |
| `internal/server`, `cmd/datawell` | `internal/server`, `cmd/whisperwell` | `internal/server`, `cmd/gidora` |
| `web/`, `compat/` | the same | the same |
| `Dockerfile`, `compose.yaml`, `scripts/`, `.github/` | the same | the same |

The release workflow, `security.yml`, `scripts/build-release.sh`, `scripts/release-text.sh` and `RELEASING.md` came later, directly from Gidora at the same commit.

## Changed here

- Names, texts and settings (`DATAWELL_...`). DataWell's own operations are under `/datawell/1/`.
- The main menu: notebooks, SQL editor, jobs and catalog.
- The database has a network of its own in `compose.yaml`.
