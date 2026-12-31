# Running DataWell

DataWell runs with Docker or Podman and Compose. Releases also have the program for Linux, for people who run their own PostgreSQL 18.

**Nothing has been released yet.** Until then, use a copy of the repository as the [README](../README.md#try-it) says. The backup steps below already work with it.

## Upgrade

[Make a backup](#make-a-backup) first. The new version changes the database when it starts, and there is no way back except the backup.

Then replace `compose.yaml` with the one from the new release, set its number as `DATAWELL_VERSION` in `.env`, and start it:

```bash
docker compose up -d
```

In a copy of the repository, run `git pull` and `docker compose up -d --build` instead. Accounts, sessions and API tokens keep working.

## Webhooks for notifications

Administrators can add webhooks that hear about jobs. Whoever has the address of a webhook can post to it, so DataWell encrypts these addresses in the database, with a key that you make once:

```bash
echo "DATAWELL_ENCRYPTION_KEY=$(openssl rand -base64 32)" >> .env
```

**Keep a copy of the key somewhere else than your backups.** Without it nobody can read the addresses, not even you, and each webhook has to be saved again.

Webhooks reach only the internet, over HTTPS. To reach a program on your own network, list the network in `DATAWELL_NOTIFICATION_NETWORKS`, such as `10.1.0.0/16`. Plain HTTP works only there.

## Make a backup

In the folder that has `compose.yaml`:

```bash
docker compose exec -T db pg_dump -U datawell -Fc datawell > datawell.dump
```

Keep the file private: it holds everyone's accounts, and files too. Keep `.env` with it. DataWell can go on running meanwhile.

If you store files in a bucket (`DATAWELL_S3_URL`), copy the bucket **after** the database. A deleted file stays in the bucket for 7 days (`DATAWELL_S3_KEEP_DAYS`), so a bucket copied later still has every file that the database copy names.

**This doesn't cover tables.** DataWell has none yet. The items that add them have to add their backup here.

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
