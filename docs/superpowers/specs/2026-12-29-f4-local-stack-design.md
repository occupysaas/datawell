# F4: Spark, Unity Catalog and storage together

Status: design approved by the maintainer in conversation (2026-12-29). The storage version changed while building, see below. This page is both spec and plan.

## Intent

Find out whether open-source parts can give people tables with real access rules, before the catalog (C1, C2) and the runner (K1) depend on it.

## Approaches

Which storage server:

1. **RustFS (picked).** Apache-2.0, one program, and it makes short-lived keys that open one folder only.
2. **SeaweedFS.** Apache-2.0, but with internal ports without sign-in, recent critical security problems, and usage reports on by default.
3. **MinIO or Garage.** AGPL, which our rules exclude.

## Decisions

- **Unity Catalog's open version enforces enough by itself** for people and tables. The check proves it. It lacks groups, so C2 either gives each member the group's permissions or answers the catalog's access questions from DataWell.
- **One Spark per person, on a network of its own.** Spark Connect has no sign-in here.
- **Each service gets only its own passwords,** made up at the first start.
- **A gateway between Spark and the storage,** added after the second review. RustFS lets any key use part of its administration, so Spark may only reach the bucket with the tables.
- **RustFS 1.0.7 instead of 1.1.0.** Delta can't create tables on 1.1.0. [engines.md](../../engines.md#why-not-rustfs-110) has the cause and the risk.

## Steps

1. Compose file, images and first setup.
2. A check with two made-up people, Ada and Ben. It plays DataWell's part in signing them in.
3. The same check in CI.
4. [engines.md](../../engines.md): versions, how access works, and limits.

## Out of scope

DataWell's own server, starting a Spark per person (K1), groups (C2), backups, and more than one machine.
