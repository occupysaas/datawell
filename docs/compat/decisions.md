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
| What people may do by default | Read. When something is shared with everyone, they get the lowest level that shows it: `CAN_READ`, or `SELECT` for tables. Changing and deleting has to be given to a person or group. Things that aren't shared stay hidden, and people manage what they make themselves. The maintainer chose this on 2026-12-30; B1, J1 and C2 follow it. |
| Changing what `admins` may do | Refused. They can manage everything. |

## Clusters (K1)

| What | DataWell |
|---|---|
| What a cluster is | One environment on one machine, for one person or service account. Several workers are refused. |
| Node types | `small` (3 GB, 2 cores), `medium` (6 GB, 4 cores) and `large` (12 GB, 8 cores). |
| Versions | One. It is also given to programs that ask for one with long support. |
| Who may create one | Administrators, and whoever has `allow-cluster-create`. Only administrators can make one for someone else. |
| Permission to attach | It shows the cluster and how it is doing. Code of a second person never runs in it. |
| Settings that DataWell can't honor | Refused, with the name of the setting. This includes `autotermination_minutes` until K2. |
| Editing a running cluster | It starts again if its size or person changes. A new name alone doesn't interrupt it. |
| Someone's account is turned off | Their clusters stop, usually within 15 seconds. |
| Who may do what with one | `CAN_ATTACH_TO` to see it, `CAN_RESTART` to start and terminate it, `CAN_MANAGE` to change or delete it and take it over. Only administrators can give it to someone else. |
| A cluster that ended by itself | `TERMINATED`, with `DRIVER_UNREACHABLE` as the reason. |
