#!/usr/bin/env bash
# Usage: scripts/check-preview.sh
# Tries preview.sh from start to finish, as someone new would, then deletes all of it.
# It uses the names of a real preview, so it refuses to run where there is one.
set -euo pipefail
cd "$(dirname "$0")/.."
export DATAWELL_PORT=${DATAWELL_PORT:-18621}
site=http://127.0.0.1:$DATAWELL_PORT
password='correct horse battery'
# left <docker command> prints what there is of a preview. If Docker fails, that isn't nothing.
left() {
	{
		docker "$@" -q --filter label=com.docker.compose.project=datawell-preview &&
			docker "$@" -q --filter label=com.docker.compose.project=datawell-preview-engines &&
			docker "$@" -q --filter label=com.occupysaas.datawell.install=datawell-preview-engines
	} || echo "docker $* failed"
}
[ -z "$(left ps -a; left volume ls)" ] || { echo "There is a preview here already, or Docker doesn't answer. This would delete it." >&2; exit 1; }
work=$(mktemp -d)
# The server sends email to this computer, which only notes who it is for.
host=$(docker network inspect bridge -f '{{(index .IPAM.Config 0).Gateway}}')
touch "$work/mail"
python3 scripts/receive-mail.py "$host" "$work/mail" &
mail=$!
export DATAWELL_URL=$site DATAWELL_SMTP_ADDR=$host:18625 DATAWELL_SMTP_FROM=datawell@example.com DATAWELL_SMTP_TLS=off
DATAWELL_ENCRYPTION_KEY=$(openssl rand -base64 32)
export DATAWELL_ENCRYPTION_KEY
finish() {
	status=$?
	if [ "$status" != 0 ]; then
		docker ps -a || true
		for c in $(left ps -a | sort -u); do docker inspect -f '== {{.Name}}' "$c"; docker logs --tail 30 "$c"; done 2>&1 || true
		./preview.sh delete --yes </dev/null || true
	fi
	kill "$mail" ${library:-} 2>/dev/null || true
	wait "$mail" ${library:-} 2>/dev/null || true
	rm -rf "$work"
	exit "$status"
}
trap finish EXIT

sign_in() { # sign_in <name>
	printf '{"email":"%s@example.com","password":"%s"}' "$1" "$password" |
		curl -sS --fail -o /dev/null -c "$work/$1" -H 'Content-Type: application/json' --data @- "$site/datawell/1/session"
}
query() { # query <name> <statement> prints the rows
	local warehouse answer
	warehouse=$(curl -sS --fail -b "$work/$1" "$site/api/2.0/sql/warehouses" | jq -r '.warehouses[0].id')
	answer=$(jq -n --arg s "$2" --arg w "$warehouse" '{statement: $s, warehouse_id: $w, wait_timeout: "30s"}' |
		curl -sS --fail -b "$work/$1" -H 'Content-Type: application/json' --data @- "$site/api/2.0/sql/statements")
	for _ in $(seq 180); do
		case $(jq -r .status.state <<<"$answer") in PENDING | RUNNING) ;; *) break ;; esac
		sleep 1
		answer=$(curl -sS --fail -b "$work/$1" "$site/api/2.0/sql/statements/$(jq -r .statement_id <<<"$answer")")
	done
	[ "$(jq -r .status.state <<<"$answer")" = SUCCEEDED ] || { echo "$1, $2: $answer" >&2; return 1; }
	jq -c .result.data_array <<<"$answer"
}
same() { [ "$2" = "$3" ] || { echo "FAILED $1: $2 instead of $3" >&2; exit 1; }; echo "ok    $1"; }

echo "Starting"
printf '%s\n' ada@example.com 'Ada Bello' "$password" | ./preview.sh | tee "$work/said"
grep -q 'NOT READY FOR PRODUCTION' "$work/said"
grep -qF "Open $site and sign in as ada@example.com." "$work/said"
sign_in ada
same "the sample tables are filled" "$(query ada 'SELECT (SELECT count(*) FROM main.bike_shop.products), (SELECT count(*) FROM main.bike_shop.customers), (SELECT count(*) FROM main.bike_shop.orders)')" '[["12","200","5000"]]'

echo "The query in README.md, as someone who isn't an administrator"
printf '%s\n' "$password" | docker compose -p datawell-preview exec -T datawell /datawell add-user -email ben@example.com -name Ben
sign_in ben
readme=$(awk '/^```sql$/ {on = 1; next} /^```$/ {on = 0} on' README.md)
same "it gives a row for each category" "$(query ben "$readme" | jq length)" 3
if query ben 'DELETE FROM main.bike_shop.orders' 2>"$work/refused"; then echo "FAILED Ben can delete the orders" >&2; exit 1; fi
same "it fails in Spark, not on the way" "$(grep -c '"state": *"FAILED"' "$work/refused")" 1
same "nothing is gone" "$(query ada 'SELECT count(*) FROM main.bike_shop.orders')" '[["5000"]]'
query ada 'CREATE TABLE main.bike_shop.mine (id INT)' >/dev/null
query ada 'INSERT INTO main.bike_shop.mine VALUES (7)' >/dev/null
echo "ok    a table can be made without saying its format"
if query ben 'SELECT * FROM main.bike_shop.mine' 2>"$work/refused"; then echo "FAILED Ben can read a table that nobody shared" >&2; exit 1; fi
same "a new table beside the samples isn't shared" "$(grep -c '"state": *"FAILED"' "$work/refused")" 1

echo "Packages come from PyPI, and only into the environment of the one who asked"
api() { # api <name> <path> [body]
	curl -sS --fail -b "$work/$1" ${3:+-H 'Content-Type: application/json' --data "$3"} "$site/api/$2"
}
id=$(api ada 2.1/clusters/create '{"spark_version":"4.3.x-scala2.13"}' | jq -r .cluster_id)
api ada 2.0/libraries/install "{\"cluster_id\":\"$id\",\"libraries\":[{\"pypi\":{\"package\":\"humanize==4.12.3\"}}]}" >/dev/null
for _ in $(seq 180); do
	said=$(api ada "2.0/libraries/cluster-status?cluster_id=$id" | jq -c '.library_statuses[0] | [.status, .messages]')
	case $said in *PENDING* | *RESOLVING* | *INSTALLING*) sleep 1 ;; *) break ;; esac
done
[[ "$said" == *'"INSTALLED"'* ]] || { echo "FAILED the package is $said" >&2; exit 1; }
folder=$(docker compose -p datawell-preview exec -T db psql -U datawell -Atc "SELECT library_folder FROM clusters WHERE cluster_id = '$id'" </dev/null)
environment=$(docker ps -q --filter label=com.occupysaas.datawell.install=datawell-preview-engines --filter "label=com.occupysaas.datawell.environment=$id-1")
[ -n "$environment" ] || { echo "FAILED the cluster has no environment" >&2; exit 1; }
load=(/opt/python/python3 -c 'import sys; sys.path.insert(0, sys.argv[1]); import humanize; print(humanize.intcomma(5000))' "/packages/$folder")
same "the environment has it, and it works" "$(docker exec "$environment" "${load[@]}")" "5,000"
for other in $(docker ps -q --filter label=com.occupysaas.datawell.install=datawell-preview-engines --filter label=com.occupysaas.datawell.environment); do
	[ "$other" = "$environment" ] && continue
	if docker exec "$other" "${load[@]}" >/dev/null 2>&1; then echo "FAILED another environment has it too" >&2; exit 1; fi
done
echo "ok    no other environment has it"

echo "A notebook runs in that environment"
api ada 2.0/workspace/import "{\"path\":\"/Users/ada@example.com/first\",\"format\":\"SOURCE\",\"language\":\"PYTHON\",\"content\":\"$(printf 'print(1)' | base64)\"}" >/dev/null
notebook=$site/datawell/1/notebooks/$(api ada '2.0/workspace/get-status?path=/Users/ada@example.com/first' | jq -r .object_id)
cell() { # cell <text> runs it as Ada, and prints how it ended and what it shows
	local run said
	run=$(jq -n --arg t "$1" --arg c "$id" '{cluster_id: $c, cells: [{cell: "a", language: "PYTHON", text: $t}]}' |
		curl -sS --fail -b "$work/ada" -H 'Content-Type: application/json' --data @- "$notebook/runs" | jq -r '.runs[0]')
	echo "$run" >"$work/run"
	for _ in $(seq 180); do
		said=$(curl -sS --fail -b "$work/ada" "$notebook/runs/$run/outputs")
		case $(jq -r .state <<<"$said") in QUEUED | RUNNING) sleep 1 ;; *) break ;; esac
	done
	jq -c '[.state, (.outputs[] | .text // .rows // .message // ([.packages[]?.name] | sort))]' <<<"$said"
}
same "Python runs, with the cluster's package" "$(cell 'import humanize
x = 5000
print(humanize.intcomma(x))')" '["SUCCEEDED","5,000\n"]'
same "its variables stay, and it reads tables" "$(cell 'print(spark.table("main.bike_shop.orders").count() == x)')" '["SUCCEEDED","True\n"]'
same "SQL runs too" "$(cell '%sql SELECT count(*) AS n FROM main.bike_shop.orders')" '["SUCCEEDED",[["5000"]]]'
same "Ben can't read what it showed" "$(curl -sS -o /dev/null -w '%{http_code}' -b "$work/ben" "$notebook/runs/$(cat "$work/run")/outputs")" 404
sample=$(api ada '2.0/workspace/export?path=/Shared/Bike%20shop%20sales&format=JUPYTER' | jq -r .content | base64 -d |
	jq -c --arg c "$id" '{cluster_id: $c, cells: [.cells[] | select(.cell_type == "code") | {cell: .id, language: "PYTHON", text: (.source | if type == "array" then join("") else . end)}]}')
example=$site/datawell/1/notebooks/$(api ben '2.0/workspace/get-status?path=/Shared/Bike%20shop%20sales' | jq -r .object_id)
curl -sS --fail -o /dev/null -b "$work/ada" -H 'Content-Type: application/json' --data "$sample" "$example/runs"
for _ in $(seq 180); do
	states=$(curl -sS --fail -b "$work/ada" "$example/runs" | jq -c '[.runs[].state] | sort')
	case $states in *QUEUED* | *RUNNING*) sleep 1 ;; *) break ;; esac
done
same "all of the example notebook runs" "$states" '["SUCCEEDED","SUCCEEDED","SUCCEEDED"]'
same "a package comes for this notebook" "$(cell '%pip install six==1.17.0')" '["SUCCEEDED",["humanize","six"]]'
curl -sS --fail -b "$work/ada" -H 'Content-Type: application/json' --data "{\"cluster_id\":\"$id\"}" "$notebook/restart"
same "after a restart it has both" "$(cell 'import humanize, six
print(six.__version__, "x" in globals())')" '["SUCCEEDED","1.17.0 False\n"]'
api ada 2.1/clusters/permanent-delete "{\"cluster_id\":\"$id\"}" >/dev/null
echo "One job checks a table in a notebook, a Python file and SQL"
job_notebook() {
	api ada 2.0/workspace/import "$(jq -nc --arg name "$1" --arg code "$2" \
		'{path: ("/Users/ada@example.com/" + $name), format:"SOURCE", language:"PYTHON", overwrite:true, content:($code | @base64)}')" >/dev/null
}
job_notebook write 'n = int(dbutils.widgets.get("count"))
spark.range(n).write.saveAsTable("main.bike_shop.job_rows")'
job_notebook read 'dbutils.notebook.exit(spark.table("main.bike_shop.job_rows").count())'
job_file() {
	api ada 2.0/workspace/import "$(jq -nc --arg name "$1" --arg code "$2" \
		'{path: ("/Users/ada@example.com/" + $name), format:"RAW", content:($code | @base64)}')" >/dev/null
}
job_file check.py 'import sys
assert spark.table("main.bike_shop.job_rows").count() == int(sys.argv[1])
print("checked")
sys.exit(0)'
job_file count.sql 'CREATE TEMPORARY VIEW few AS SELECT * FROM main.bike_shop.job_rows; SELECT count(*) FROM few WHERE id < CAST(:count AS BIGINT)'
warehouse=$(api ada 2.0/sql/warehouses | jq -er '.warehouses[0].id')
job=$(api ada 2.2/jobs/create '{"parameters":[{"name":"count","default":"1"}],"tasks":[
	{"task_key":"write","notebook_task":{"notebook_path":"/Users/ada@example.com/write"}},
	{"task_key":"python","depends_on":[{"task_key":"write"}],"spark_python_task":{"python_file":"/Users/ada@example.com/check.py","parameters":["{{job.parameters.count}}"]}},
	{"task_key":"sql","depends_on":[{"task_key":"python"}],"sql_task":{"warehouse_id":"'"$warehouse"'","file":{"path":"/Users/ada@example.com/count.sql"}}},
	{"task_key":"read","depends_on":[{"task_key":"sql"}],"notebook_task":{"notebook_path":"/Users/ada@example.com/read"}}]}' | jq -r .job_id)
run=$(api ada 2.2/jobs/run-now "{\"job_id\":$job,\"job_parameters\":{\"count\":\"13\"}}" | jq -r .run_id)
for _ in $(seq 240); do
	said=$(api ada "2.2/jobs/runs/get?run_id=$run")
	if jq -e '.state.result_state' <<<"$said" >/dev/null; then break; fi
	sleep 1
done
same "all four tasks succeeded" "$(jq -r .state.result_state <<<"$said")" SUCCESS
task=$(jq -r '.tasks[] | select(.task_key == "python") | .run_id' <<<"$said")
same "Python checked the rows" "$(api ada "2.2/jobs/runs/get-output?run_id=$task" | jq -r .logs)" checked
task=$(jq -r '.tasks[] | select(.task_key == "sql") | .run_id' <<<"$said")
same "SQL counted the rows" "$(api ada "2.2/jobs/runs/get-output?run_id=$task" | jq -r '.sql_output.file_output.query_result.rows[0].values[0].string_value')" 13
task=$(jq -r '.tasks[] | select(.task_key == "read") | .run_id' <<<"$said")
same "the last notebook saw the requested rows" "$(api ada "2.2/jobs/runs/get-output?run_id=$task" | jq -r .notebook_output.result)" 13
echo "A job uses a secret of the account that it runs as"
api ada 2.0/secrets/scopes/create '{"scope":"shop"}' >/dev/null
api ada 2.0/secrets/put '{"scope":"shop","key":"salt","string_value":"only-for-this-check"}' >/dev/null
job_notebook secret 'from pyspark.sql import functions as F
salt = dbutils.secrets.get("shop", "salt")
assert salt == "only-" + "for-this-check"
rows = spark.range(1).select(F.sha2(F.lit(salt), 256).alias("hash"), F.lit(salt).alias("salt"))
display(rows)
assert len(rows.first()["hash"]) == 64
dbutils.notebook.exit(f"{len(salt)} {salt}")'
run=$(api ada 2.2/jobs/runs/submit '{"tasks":[{"task_key":"secret","notebook_task":{"notebook_path":"/Users/ada@example.com/secret"}}]}' | jq -er .run_id)
for _ in $(seq 240); do
	said=$(api ada "2.2/jobs/runs/get?run_id=$run")
	if jq -e '.state.result_state' <<<"$said" >/dev/null; then break; fi
	sleep 1
done
same "the job with a secret succeeded" "$(jq -r .state.result_state <<<"$said")" SUCCESS
task=$(jq -r '.tasks[0].run_id' <<<"$said")
same "its result is blacked out" "$(api ada "2.2/jobs/runs/get-output?run_id=$task" | jq -r .notebook_output.result)" "19 ██████"
step=$(curl -sS --fail -b "$work/ada" "$site/datawell/1/jobs/runs/$run/details" | jq -er '.steps[0].tries[0].step_id')
curl -sS --fail -b "$work/ada" "$site/datawell/1/jobs/runs/$run/steps/$step/outputs" >"$work/outputs"
same "its table is blacked out" "$(jq -r '[.cells[].outputs[] | select(.kind == "table")][0].rows[0][1]' "$work/outputs")" "██████"
if grep -q only-for-this-check "$work/outputs"; then echo "FAILED the results have the secret" >&2; exit 1; fi
echo "The client library for Go makes a job, starts it, and then lets a schedule start it, beside the next check"
token=$(api ada 2.0/token/create '{"comment":"check","lifetime_seconds":3600}' | jq -er .token_value)
go -C api/tools test -c -o "$work/check" ./mock
DATAWELL_LIVE_URL=$site DATAWELL_LIVE_TOKEN=$token DATAWELL_LIVE_USER=ada@example.com \
	"$work/check" -test.v -test.run TestDatabricksSDKGoJobs >"$work/library" 2>&1 &
library=$!
echo "Mend a failed notebook and repair the same run"
job_notebook mend 'import time
time.sleep(2)
raise ValueError("before repair")'
job=$(api ada 2.2/jobs/create '{"health":{"rules":[{"metric":"RUN_DURATION_SECONDS","op":"GREATER_THAN","value":1}]},"email_notifications":{"on_failure":["broke@example.com"],"on_success":["mended@example.com"],"on_duration_warning_threshold_exceeded":["late@example.com"]},"tasks":[{"task_key":"mend","notebook_task":{"notebook_path":"/Users/ada@example.com/mend"}}]}' | jq -er .job_id)
run=$(api ada 2.2/jobs/run-now "{\"job_id\":$job}" | jq -er .run_id)
for expected in FAILED SUCCESS; do
	if [ "$expected" = SUCCESS ]; then
		job_notebook mend 'import time
time.sleep(2)
dbutils.notebook.exit("mended")'
		api ada 2.2/jobs/runs/repair "{\"run_id\":$run,\"rerun_all_failed_tasks\":true}" | jq -e .repair_id >/dev/null
	fi
	for _ in $(seq 240); do
		said=$(api ada "2.2/jobs/runs/get?run_id=$run")
		if jq -e '.state.result_state' <<<"$said" >/dev/null; then break; fi
		sleep 1
	done
	same "notebook should end as $expected" "$(jq -r .state.result_state <<<"$said")" "$expected"
	warnings=$((${warnings:-0} + 1))
	same "one message each time that it took long" "$(curl -sS --fail -b "$work/ada" "$site/datawell/1/jobs/runs/$run/messages" | jq '[.messages[] | select(.event | contains("duration"))] | length')" "$warnings"
done
for _ in $(seq 60); do
	said=$(curl -sS --fail -b "$work/ada" "$site/datawell/1/jobs/runs/$run/messages" | jq -c '[.messages[] | .event + " " + .status] | sort')
	if [[ $said != *waiting* ]]; then break; fi
	sleep 1
done
same "all messages were sent" "$said" '["jobs.on_duration_warning_threshold_exceeded sent","jobs.on_duration_warning_threshold_exceeded sent","jobs.on_failure sent","jobs.on_success sent"]'
wait "$library" || { cat "$work/library"; exit 1; }
same "the library saw both runs succeed" "$(grep -c '^--- PASS: TestDatabricksSDKGoJobs' "$work/library")" 1
same "one email said that it failed, one that it worked, and one each time that it took long" "$(sort "$work/mail" | tr '\n' ' ')" "broke@example.com late@example.com late@example.com mended@example.com "

echo "Stopping keeps the data"
./preview.sh stop </dev/null
same "nothing runs" "$(left ps)" ""
./preview.sh </dev/null | tee "$work/said"
grep -q 'The sample data is there already' "$work/said"
sign_in ada
same "the tables are still there" "$(query ada 'SELECT id FROM main.bike_shop.mine')" '[["7"]]'

echo "The sample data can be added again, as a failed setup says"
query ada 'DROP SCHEMA main.bike_shop CASCADE' >/dev/null
docker compose -p datawell-preview exec -T datawell /datawell add-sample-data -email ada@example.com </dev/null | grep '^Done'
same "it is all there" "$(query ben 'SELECT count(*) FROM main.bike_shop.orders')" '[["5000"]]'

echo "Deleting leaves nothing"
if ./preview.sh delete </dev/null; then echo "FAILED it deletes without being sure" >&2; exit 1; fi
./preview.sh delete --yes </dev/null
same "no containers" "$(left ps -a)" ""
same "no volumes" "$(left volume ls)" ""
same "no networks" "$(left network ls)" ""
echo "All good"
