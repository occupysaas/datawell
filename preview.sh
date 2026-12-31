#!/usr/bin/env bash
# Usage: ./preview.sh [start | stop | delete]
# Starts everything that DataWell's preview needs on this computer: DataWell, the catalog,
# the storage and the runner that starts Spark. `stop` keeps the data, `delete` doesn't.
# It needs Docker 28 or later and about 8 GB of free memory.
#
# NOT READY FOR PRODUCTION. Use it only with made-up data and people you trust.
set -euo pipefail
cd "$(dirname "$0")"
unset COMPOSE_PROJECT_NAME COMPOSE_FILE COMPOSE_PROFILES

engines() { docker compose --project-directory deploy/engines -f deploy/engines/compose.yaml -f deploy/engines/compose.datawell.yaml --profile runner "$@"; }
server() { docker compose -f compose.yaml -f compose.catalog.yaml -f compose.runner.yaml "$@"; }
fail() { echo "$*" >&2; exit 1; }
warning() {
	cat <<'TEXT'

  PREVIEW: NOT READY FOR PRODUCTION
  Use it only with made-up data and people you trust. It hasn't had a full security
  review, and nobody has properly tested yet whether code can break out of its sandbox.
  Things may break or change, and you may not be able to keep your data when you upgrade.

TEXT
}
# The environments that the runner started. Compose doesn't know them.
environments() {
	local ours=(--filter label=com.occupysaas.datawell.install=datawell-engines --filter label=com.occupysaas.datawell.environment)
	engines stop runner
	docker ps -aq "${ours[@]}" | xargs -r docker rm -f >/dev/null
}
networks() {
	docker network ls -q --filter label=com.occupysaas.datawell.install=datawell-engines --filter label=com.occupysaas.datawell.environment | xargs -r docker network rm >/dev/null
}

command -v curl >/dev/null || fail "Install curl first."
command -v docker >/dev/null || fail "Install Docker first: https://docs.docker.com/engine/install/"
version=$(docker version -f '{{.Server.Version}}' 2>/dev/null) || fail "Docker isn't running, or you may not use it."
if docker --version | grep -qi podman || [ "${version%%.*}" -lt 28 ]; then fail "This needs Docker 28 or later. Podman doesn't work."; fi

case ${1:-start} in
start) ;;
stop)
	environments
	server down
	engines down
	networks
	echo "Stopped. ./preview.sh starts it again, with your data."
	exit
	;;
delete)
	if [ -t 0 ]; then
		read -rp "This deletes DataWell with all its accounts, notebooks and tables. Type delete to go on: " answer
		[ "$answer" = delete ] || fail "Nothing was deleted."
	fi
	environments
	server down --volumes
	engines down --volumes
	networks
	echo "Deleted."
	exit
	;;
*) fail "Usage: ./preview.sh [start | stop | delete]" ;;
esac

warning
[ "$(docker info -f '{{.MemTotal}}')" -gt 7000000000 ] || echo "Docker has less than 8 GB of memory, so queries may not start." >&2
echo "Building. The first time, this takes 5 to 15 minutes."
engines build -q spark runner
server build -q datawell
echo "Starting the catalog and the storage"
engines up -d --quiet-pull --wait catalog
# Without what it depends on: the catalog is only set up once DataWell runs.
engines up -d --no-deps runner
echo "Starting DataWell"
server up -d --quiet-pull
site=http://127.0.0.1:${DATAWELL_PORT:-$(sed -n 's/^DATAWELL_PORT=//p' .env 2>/dev/null || true)}
[ "$site" != http://127.0.0.1: ] || site=${site}8080
for _ in $(seq 60); do curl -fsS "$site/healthz" >/dev/null 2>&1 && break; sleep 1; done
curl -fsS "$site/healthz" >/dev/null || fail "DataWell doesn't answer at $site. See: docker compose logs datawell"
engines up --no-deps --exit-code-from catalog-setup catalog-setup

admin=$(server exec -T db psql -U datawell -Atc "SELECT email FROM users WHERE administrator AND active AND NOT removed AND email IS NOT NULL ORDER BY user_id LIMIT 1" </dev/null)
if [ -z "$admin" ]; then
	echo
	echo "Make your account. You can do anything with it."
	read -rp "Email address: " admin
	read -rp "Your name: " name
	if [ -t 0 ]; then
		server exec datawell /datawell add-user -email "$admin" -name "$name" -admin
	else
		server exec -T datawell /datawell add-user -email "$admin" -name "$name" -admin
	fi
fi
server exec -T datawell /datawell add-sample-data -email "$admin" </dev/null
warning
echo "Open $site and sign in as $admin."
