#!/usr/bin/env bash
# Usage: deploy/engines/check.sh
# Starts the engines with their own project name, tries what docs/engines.md
# promises, then deletes all of it. Never prints a key or a token.
set -euo pipefail
cd "$(dirname "$0")"

export COMPOSE_PROJECT_NAME=datawell-engines-check COMPOSE_FILE=compose.yaml:compose.check.yaml
export DATAWELL_ENGINES_ISSUER=http://check:8000 ADMIN_TOKEN=
finish() {
	status=$?
	if [ "$status" != 0 ]; then
		docker compose ps -a || true
		docker compose logs --tail 60 || true
	fi
	docker compose down --volumes --remove-orphans || status=1
	exit "$status"
}
trap finish EXIT

docker compose build spark check
docker compose up -d --wait --wait-timeout 240 spark spark-ben

ADMIN_TOKEN=$(docker compose exec -T catalog /run.sh bin/uc-admin-token)
docker compose run --rm -T --use-aliases check

echo "From inside Spark"
addresses() { # addresses <service>... prints service=address for each of its networks
	local service
	for service; do
		docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}} {{end}}' "$(docker compose ps -q "$service")" |
			tr ' ' '\n' | sed -n "s/^\(.\+\)$/$service=\1/p"
	done
}
for pair in "spark spark-ben" "spark-ben spark"; do
	read -r inside other <<<"$pair"
	mapfile -t targets < <(addresses db storage "$other")
	docker compose exec -T "$inside" python3 - "${targets[@]}" <spark/inside.py
done
docker compose exec -T spark python3 -I - <spark/licences.py

echo "Restarting keeps the tables"
docker compose down
docker compose up -d --wait --wait-timeout 240 spark
ADMIN_TOKEN=$(docker compose exec -T catalog /run.sh bin/uc-admin-token)
docker compose run --rm -T --use-aliases check python -u /check.py again

echo "The storage restarts alone and gets another address"
address() { docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' "$(docker compose ps -q storage)"; }
before=$(address)
docker compose stop storage
# The hard case: the gateway looks for the storage while it is down.
for _ in $(seq 60); do
	missed=$(docker compose logs files 2>&1 | grep -c 'storage could not be resolved' || true)
	[ "$missed" = 0 ] || break
	sleep 1
done
[ "$missed" != 0 ] || { echo "The gateway never looked for the storage while it was down, so this proves nothing." >&2; exit 1; }
# Takes the address that the storage had.
docker compose run -d --rm --no-deps --entrypoint sleep bucket 120
docker compose up -d --no-deps --wait storage
[ "$(address)" != "$before" ] || { echo "The storage kept its address, so this proves nothing." >&2; exit 1; }
# Without a key, the storage refuses with 403. The gateway alone answers 502 or 504.
docker compose exec -T spark python3 - <<'PYTHON'
import time
import urllib.error
import urllib.request

for _ in range(20):
    try:
        status = urllib.request.urlopen("http://files:9000/datawell", timeout=10).status
    except urllib.error.HTTPError as error:
        status = error.code
    except OSError as error:
        status = error
    if status == 403:
        break
    time.sleep(1)
else:
    raise SystemExit(f"FAILED the gateway doesn't find the storage again: {status}")
print("ok    the gateway finds the storage again")
PYTHON
docker compose run --rm -T --use-aliases check python -u /check.py again
echo "All good"
