## Install it with Docker

This starts DataWell and its database. The image is for amd64 and arm64.

```sh
mkdir datawell && cd datawell
curl -fsSLO https://raw.githubusercontent.com/@REPOSITORY@/@TAG@/compose.yaml
echo DATAWELL_VERSION=@VERSION@ > .env
docker compose up -d
docker compose run --rm datawell add-user -email you@example.com -name "Your name" -admin
```

The last command asks for a password. Then open <http://127.0.0.1:8080>. Only your computer can reach it.

[Running DataWell](https://github.com/@REPOSITORY@/blob/@TAG@/docs/running.md) says how to upgrade it and how to make backups.

## Run the program itself

Each archive has the program for Linux and the licences of everything in it. It needs PostgreSQL 18. `datawell help` lists the settings.

## Check what you downloaded

```sh
sha256sum --ignore-missing -c SHA256SUMS
gh attestation verify datawell_@VERSION@_linux_amd64.tar.gz --repo @REPOSITORY@
gh attestation verify oci://ghcr.io/@REPOSITORY@:@VERSION@ --repo @REPOSITORY@
```

Image: `ghcr.io/@REPOSITORY@:@VERSION@@@DIGEST@`
