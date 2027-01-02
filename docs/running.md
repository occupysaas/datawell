# Running DataWell

DataWell runs with Docker or Podman and Compose. Releases also have the program for Linux, for people who run their own PostgreSQL 18.

> [!WARNING]
> **Preview: not ready for production.** Use it only with made-up data and people you trust. It hasn't had a full security review, and nobody has yet properly tested whether code can break out of its sandbox. Things may break or change, and you may not be able to keep your data when you upgrade.

The [README](../README.md#try-it) says how to start the preview, with tables and SQL. The steps below are for the app and its database.

## Upgrade

[Make a backup](#make-a-backup) first. The new version changes the database when it starts, and there is no way back except the backup.

Then replace `compose.yaml` with the one from the new release, set its number as `DATAWELL_VERSION` in `.env`, and start it:

```bash
docker compose up -d
```

In a copy of the repository, run `git pull` and `docker compose up -d --build` instead. Accounts, sessions and API tokens keep working.

## Webhooks for notifications

Administrators can add webhooks that hear about jobs, under **Administration > Notifications**. **Send test** there shows whether one works. Whoever has the address of a webhook can post to it, so DataWell encrypts these addresses in the database, with a key that you make once:

```bash
echo "DATAWELL_ENCRYPTION_KEY=$(openssl rand -base64 32)" >> .env
```

**Keep a copy of the key somewhere else than your backups.** Without it nobody can read the addresses, not even you, and each webhook has to be saved again.

Webhooks reach only the internet, over HTTPS. To reach a program on your own network, list the network in `DATAWELL_NOTIFICATION_NETWORKS`, such as `10.1.0.0/16`. Plain HTTP works only there.

## Secrets

People can keep passwords and keys in DataWell instead of in notebooks. Their values are encrypted with the same `DATAWELL_ENCRYPTION_KEY` as the webhooks, so set it as shown above. **If you lose the key, the values are lost too.** A backup without the key doesn't bring them back.

Open **Secrets** in the menu. Administrators see it, and so does everyone who may create clusters or use a secret.

1. **New scope** makes a named set of secrets, such as `sales`. Only you and administrators can use it at first.
2. **Add secret** saves a name and a value. The page never shows the value again. To change it, choose **Replace value**.
3. **Access** shares the whole scope with a person, a service account or a group. "Can use" lets them read the values, "Can edit" also lets them save and delete secrets, and "Can manage" also lets them share and delete the scope.

Whoever can use a scope can find out its values. If you stop sharing it with someone, also replace the values where they come from.

The history records who made, changed, shared, deleted and read a secret, and never its value. Programs can do all of this through the [compatible API](compat/api.md), with a client library or `/api/2.0/secrets`. [Notebooks and jobs](running-code.md#passwords-and-keys) read secrets by name.

## Make a backup

In the folder that has `compose.yaml`:

```bash
docker compose exec -T db pg_dump -U datawell -Fc datawell > datawell.dump
```

Keep the file private: it holds everyone's accounts, and files too. Keep `.env` with it. DataWell can go on running meanwhile.

If you store files in a bucket (`DATAWELL_S3_URL`), copy the bucket **after** the database. A deleted file stays in the bucket for 7 days (`DATAWELL_S3_KEEP_DAYS`), so a bucket copied later still has every file that the database copy names.

**This doesn't cover tables.** They are in the storage and the catalog of `deploy/engines`, and the preview has no backup for them. Don't keep anything there that you can't make again.

## Restore a backup

Use the version that the backup is from, or a newer one. Put its `compose.yaml` and your `.env` into a new, empty folder. If this computer had a DataWell before, `docker compose down --volumes` removes it **with all its data**.

Fill the empty database before DataWell starts:

```bash
docker compose up -d --wait db
docker compose exec -T db pg_restore -U datawell -d datawell --exit-on-error < datawell.dump
docker compose up -d
```

Everyone signs in as before. If your files are in a bucket, this lists the ones that are missing:

```bash
docker compose run --rm datawell check-files
```
