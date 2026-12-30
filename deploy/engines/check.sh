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
docker compose exec -T spark python3 - spark-ben <spark/inside.py
docker compose exec -T spark-ben python3 - spark <spark/inside.py

echo "Restarting keeps the tables"
docker compose down
docker compose up -d --wait --wait-timeout 240 spark
ADMIN_TOKEN=$(docker compose exec -T catalog /run.sh bin/uc-admin-token)
docker compose run --rm -T --use-aliases check python -u /check.py again
echo "All good"
