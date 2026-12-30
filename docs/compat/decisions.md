# Decisions about compatible behavior

Where the [permitted sources](../../CLEAN_ROOM.md#permitted-sources) leave something open, DataWell does this.

## People, groups and tokens (A1)

| What | DataWell |
|---|---|
| Who may list people and groups | Administrators only. Everyone may ask who they are themselves (`Me`). |
| Groups in groups | Not possible. Members are people and service accounts. |
| Filters in lists | One comparison with `eq`, `ne`, `co` or `sw`. |
| Longest page | 1000 entries, and 100 if `count` isn't given. |
| Changing `userName` | Refused, because it is how someone signs in. |
| `groups` and `roles` of a person | Ignored when a person is made or replaced. Change the group instead. A `PATCH` that names them is refused. |
| Built-in groups | They are called `admins` and `users`, and keep their names. |
| Deleting a person | The account is turned off and no longer listed. Making the same address again brings it back. |
| Tokens for only some operations (`scopes`) | Refused, rather than making a token that can do more than asked. |
| Token without `lifetime_seconds` | It doesn't end by itself, unless it was made with a token that does. |

## Permissions (A1)

| What | DataWell |
|---|---|
| Who sees who may do what | Whoever can manage the object. |
| An object that someone may not see | The same answer as for one that doesn't exist: 404. |
| `PUT` without an owner | The owner stays. |
| Changing what `admins` may do | Refused. They can manage everything. |
