#!/usr/bin/env bash
# Usage: scripts/smoke-compose.sh
# Builds the image and tries compose.yaml as README.md describes it, with its
# own project name and port, then deletes all of it. Never prints a password.
set -euo pipefail
cd "$(dirname "$0")/.."

export COMPOSE_PROJECT_NAME=datawell-smoke DATAWELL_VERSION=smoke DATAWELL_PORT=${DATAWELL_PORT:-18620}
site=http://127.0.0.1:$DATAWELL_PORT
work=$(mktemp -d)
finish() {
	status=$?
	[ "$status" = 0 ] || docker compose logs --tail 50 datawell db || true
	docker compose down --volumes || status=1
	docker image rm ghcr.io/occupysaas/datawell:smoke || status=1
	rm -rf "$work"
	exit "$status"
}
trap finish EXIT

# sign_in <password> prints the HTTP status.
sign_in() {
	printf '{"email":"ada@example.com","password":"%s"}' "$1" |
		curl -sS -o "$work/answer" -c "$work/cookies" -w '%{http_code}' \
			-H 'Content-Type: application/json' --data @- "$site/datawell/1/session"
}

docker compose up -d --build
curl -sS --fail --retry 60 --retry-delay 2 --retry-all-errors "$site/healthz"
echo

echo "Add an account and sign in"
password=$(openssl rand -hex 16)
printf '%s\n' "$password" |
	docker compose run --rm -T datawell add-user -email ada@example.com -name "Ada Bello" -admin
[ "$(sign_in wrong-password)" = 401 ]
[ "$(sign_in "$password")" = 200 ]
curl -sS --fail -b "$work/cookies" "$site/datawell/1/people" | grep -q '"Ada Bello"'
curl -sS --fail "$site/" | grep -q '<div id="app">'

echo "Only the server reaches the database"
image=$(docker inspect -f '{{.Config.Image}}' "$(docker compose ps -q db)")
reach() { docker run --rm --network "${COMPOSE_PROJECT_NAME}_$1" --entrypoint pg_isready "$image" -h db -t 5; }
reach database
# 2 is "no answer". Anything else means that the check itself didn't work.
status=0
reach default || status=$?
[ "$status" = 2 ] || { echo "From the default network, pg_isready ended with $status instead of 2." >&2; exit 1; }

echo "Stopping keeps the data"
docker compose down
docker compose up -d
curl -sS --fail --retry 60 --retry-delay 2 --retry-all-errors "$site/healthz"
[ "$(sign_in "$password")" = 200 ]

echo "A backup can be restored, as docs/running.md describes it"
docker compose exec -T db pg_dump -U datawell -Fc datawell >"$work/datawell.dump"
docker compose down --volumes
docker compose up -d --wait db
docker compose exec -T db pg_restore -U datawell -d datawell --exit-on-error <"$work/datawell.dump"
docker compose up -d
curl -sS --fail --retry 60 --retry-delay 2 --retry-all-errors "$site/healthz"
[ "$(sign_in "$password")" = 200 ]
curl -sS --fail -b "$work/cookies" "$site/datawell/1/people" | grep -q '"Ada Bello"'

echo "The image has its licences"
docker compose cp datawell:/licenses "$work/"
for file in LICENSE NOTICE THIRD-PARTY-LICENSES.txt; do [ -s "$work/licenses/$file" ]; done
echo "All good"
