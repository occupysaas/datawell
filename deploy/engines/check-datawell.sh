#!/usr/bin/env bash
# Usage: deploy/engines/check-datawell.sh
# Starts DataWell connected to Unity Catalog (provider=opa), Spark, and storage,
# verifies C1 Steps 2, 5 and 6 end-to-end (including moving from Casbin to OPA
# without losing tables), then deletes all of it. Never prints a key or a token.
set -euo pipefail
cd "$(dirname "$0")"

ENGINE_PROJ=datawell-engines-c1-check
SERVER_PROJ=datawell-server-c1-check
CONTAINER_CLI=${CONTAINER_CLI:-docker}
if ! command -v "$CONTAINER_CLI" >/dev/null 2>&1 && command -v podman >/dev/null 2>&1; then
	CONTAINER_CLI=podman
fi

eng_casbin() {
	COMPOSE_PROJECT_NAME="$ENGINE_PROJ" \
	COMPOSE_FILE="compose.yaml" \
	"$CONTAINER_CLI" compose "$@"
}

eng() {
	COMPOSE_PROJECT_NAME="$ENGINE_PROJ" \
	COMPOSE_FILE="compose.yaml:compose.datawell.yaml" \
	DATAWELL_ENGINES_ISSUER="http://datawell:8080" \
	DATAWELL_POLICY_URL="http://datawell:8081/v1/data/uc/authz" \
	"$CONTAINER_CLI" compose "$@"
}

srv() {
	COMPOSE_PROJECT_NAME="$SERVER_PROJ" \
	DATAWELL_CATALOG_NETWORK="${ENGINE_PROJ}_catalog" \
	DATAWELL_PORT="${DATAWELL_C1_PORT:-18999}" \
	"$CONTAINER_CLI" compose -f ../../compose.yaml -f ../../compose.catalog.yaml "$@"
}

STATE_VOL="${ENGINE_PROJ}_check-state"
finish() {
	status=$?
	if [ "$status" != 0 ]; then
		eng ps -a || true
		srv ps -a || true
		eng logs --tail 60 catalog catalog-setup || true
		srv logs --tail 60 datawell || true
	fi
	"$CONTAINER_CLI" rm -f "${ENGINE_PROJ}-checker" >/dev/null 2>&1 || true
	srv down --timeout 10 --volumes --remove-orphans || status=1
	eng down --timeout 10 --volumes --remove-orphans || status=1
	"$CONTAINER_CLI" volume rm -f "$STATE_VOL" >/dev/null 2>&1 || true
	exit "$status"
}
trap finish EXIT

echo "Building images"
eng build spark
"$CONTAINER_CLI" build -q -t datawell-engines-check:dev ./tools
srv build datawell
"$CONTAINER_CLI" volume create "$STATE_VOL" >/dev/null

echo "Step 2: Starting engines BEFORE DataWell (setup.sh retries on 503)"
eng up -d --wait --wait-timeout 180 catalog files
eng up -d catalog-setup
srv up -d --wait --wait-timeout 180 datawell
for _ in $(seq 60); do
	if [ "$("$CONTAINER_CLI" inspect -f '{{.State.Running}}' "${ENGINE_PROJ}-catalog-setup-1" 2>/dev/null || echo false)" = "false" ]; then
		break
	fi
	sleep 2
done
setup_rc="$("$CONTAINER_CLI" inspect -f '{{.State.ExitCode}}' "${ENGINE_PROJ}-catalog-setup-1")"
[ "$setup_rc" = "0" ] || { echo "catalog-setup failed with $setup_rc" >&2; eng logs catalog-setup >&2; exit 1; }
echo "ok    engines started before DataWell and setup.sh completed after DataWell came up"

eng up -d --no-deps --wait --wait-timeout 180 spark

echo "Step 2: Policy port (:8081) answers on catalog network, and Spark cannot reach DataWell (:8080 or :8081)"
"$CONTAINER_CLI" run --rm --network "${ENGINE_PROJ}_catalog" datawell-engines-check:dev python -c '
import json, urllib.request
for url, data in [
    ("http://datawell:8080/healthz", None),
    ("http://datawell:8081/v1/data/uc/authz", b"{}"),
]:
    req = urllib.request.Request(url, data=data, method="POST" if data is not None else "GET")
    with urllib.request.urlopen(req, timeout=5) as r:
        assert r.status == 200, (url, r.status)
        if data is not None:
            assert json.loads(r.read()) == {"result": {"allow": False}}
'
dw_ips="$("$CONTAINER_CLI" inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}} {{end}}' "${SERVER_PROJ}-datawell-1")"
[ -n "$(echo "$dw_ips" | xargs)" ] || { echo "could not inspect datawell IPs" >&2; exit 1; }
"$CONTAINER_CLI" exec "${ENGINE_PROJ}-spark-1" python3 -c '
import socket, sys
hosts = ["datawell"] + sys.argv[1:]
for h in hosts:
    for port in (8080, 8081):
        try:
            s = socket.create_connection((h, port), timeout=2)
            s.close()
            raise SystemExit(f"spark reached {h}:{port}")
        except OSError:
            pass
' $dw_ips
echo "ok    policy port :8081 answers on catalog network and spark cannot reach datawell :8080 or :8081"

echo "Creating DataWell users (admin, ada, ben, demote)"
for spec in \
	"admin@example.com:Admin:-admin" \
	"ada@example.com:Ada:" \
	"ben@example.com:Ben:" \
	"demote@example.com:Demote:-admin"; do
	IFS=: read -r email name flag <<<"$spec"
	echo "correct horse battery" | srv exec -T datawell /datawell add-user -email "$email" -name "$name" ${flag:+$flag}
done

run_checker() {
	"$CONTAINER_CLI" run --rm \
		--name "${ENGINE_PROJ}-checker" \
		--user root \
		--network "${ENGINE_PROJ}_spark" \
		--network "${ENGINE_PROJ}_catalog" \
		-e DATAWELL_URL="http://datawell:8080" \
		-e CATALOG_URL="http://catalog:8080" \
		-e STORAGE_URL="http://files:9000" \
		-e SPARK_HOST="spark" \
		-e SIGNING_KEY_FILE="/keys/signing-key.pem" \
		-v "${SERVER_PROJ}_catalog-signing-key:/keys:ro" \
		-v "${STATE_VOL}:/tmp" \
		-v "$PWD/tools/check_datawell.py:/check_datawell.py:ro" \
		datawell-engines-check:dev \
		python -u /check_datawell.py "$@"
}

echo "Running Phase 1 (Steps 2, 5, 6: Spark managed + external tables, staging table, storage places, demoted admin)"
run_checker phase1

echo "Granting Ben USE_SCHEMA + SELECT on main.sales.managed_orders in catalog_grants"
read -r ben_id sales_id managed_id <<<"$("$CONTAINER_CLI" run --rm -v "${STATE_VOL}:/tmp:ro" datawell-engines-check:dev python -c 'import json; d=json.load(open("/tmp/state.json")); print(d["ben_id"], d["sales_id"], d["managed_id"])')"
srv exec -T db psql -U datawell -d datawell -c \
	"INSERT INTO catalog_grants (securable_type, securable_id, privilege, user_id) VALUES ('schema', '$sales_id', 'USE_SCHEMA', $ben_id), ('table', '$managed_id', 'SELECT', $ben_id);"

echo "Running Phase 2 (Ben reads table after grant, then deactivated Ben gets nothing)"
run_checker phase2

echo "Step 2: Catalog refuses everything (503) while DataWell is down, then recovers without catalog restart"
dw_cat_ip_before="$("$CONTAINER_CLI" inspect -f "{{with index .NetworkSettings.Networks \"${ENGINE_PROJ}_catalog\"}}{{.IPAddress}}{{end}}" "${SERVER_PROJ}-datawell-1")"
echo "datawell IP on ${ENGINE_PROJ}_catalog before restart: ${dw_cat_ip_before}"
srv stop datawell
run_checker down
srv start datawell
for _ in $(seq 60); do
	curl -fsS -o /dev/null "http://127.0.0.1:${DATAWELL_C1_PORT:-18999}/healthz" && break
	sleep 1
done
dw_cat_ip_after="$("$CONTAINER_CLI" inspect -f "{{with index .NetworkSettings.Networks \"${ENGINE_PROJ}_catalog\"}}{{.IPAddress}}{{end}}" "${SERVER_PROJ}-datawell-1")"
echo "datawell IP on ${ENGINE_PROJ}_catalog after restart: ${dw_cat_ip_after}"
run_checker recovered

echo "Two setups: Moving from standalone Casbin back to OPA preserves existing tables"
eng_casbin up -d --force-recreate --no-deps --wait catalog
eng up -d --force-recreate --no-deps --wait catalog
run_checker recovered

echo "All C1 DataWell+engines checks passed"
