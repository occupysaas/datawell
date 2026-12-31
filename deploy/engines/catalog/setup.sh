#!/bin/bash
# Tells the catalog about the storage, creates the first catalog ("main"), and
# ensures DataWell's own catalog account exists. It runs at every start and
# leaves alone what is already there.
set -euo pipefail
server=http://catalog:8080
token=$(bin/uc-admin-token)
uc() { bin/uc --server "$server" --auth_token "$token" --output json "$@" 2>&1; }

# In the DataWell-attached setup (provider=opa), DataWell may still be starting
# when the engines start. Retry 503 UNAVAILABLE for up to two minutes so either
# startup order works; the standalone engines setup fails fast as before.
# Only inspect error responses (never match "503" inside a successful JSON ID or
# timestamp).
call_uc() {
	local deadline=$((SECONDS + 120)) answer rc
	while true; do
		rc=0
		answer=$(uc "$@") || rc=$?
		if [ "${DATAWELL_WAIT_503:-0}" = "1" ] \
			&& { [ "$rc" -ne 0 ] || grep -qE 'ApiException|"error_code"' <<<"$answer"; } \
			&& grep -qE '503|UNAVAILABLE' <<<"$answer" \
			&& [ "$SECONDS" -lt "$deadline" ]; then
			sleep 2
			continue
		fi
		printf '%s\n' "$answer"
		return 0
	done
}

# The command exits with 0 even if it refuses its arguments, so only an answer
# that has the name counts.
ensure() { # ensure <kind> <name> <options to create it>
	local kind=$1 name=$2 answer
	shift 2
	answer=$(call_uc "$kind" get --name "$name")
	if grep -q "\"name\":\"$name\"" <<<"$answer"; then return; fi
	answer=$(call_uc "$kind" create --name "$name" "$@")
	if grep -q "\"name\":\"$name\"" <<<"$answer"; then
		echo "created $kind $name"
		return
	fi
	echo "Could not create $kind $name:" >&2
	head -n 5 <<<"$answer" >&2
	exit 1
}

ensure_datawell_user() {
	local email=datawell@service.invalid answer
	answer=$(call_uc user list --filter "userName eq \"$email\"")
	if grep -q "\"email\":\"$email\"" <<<"$answer"; then
		if grep -q '"external_id":"datawell"' <<<"$answer"; then
			return
		fi
		echo "Existing user $email does not have external_id \"datawell\":" >&2
		head -n 5 <<<"$answer" >&2
		exit 1
	fi
	answer=$(call_uc user create --name DataWell --email "$email" --external_id datawell)
	if grep -q "\"email\":\"$email\"" <<<"$answer" && grep -q '"external_id":"datawell"' <<<"$answer"; then
		echo "created user $email"
		return
	fi
	echo "Could not create user $email:" >&2
	head -n 5 <<<"$answer" >&2
	exit 1
}

# With a role, the catalog gives out keys that end after an hour and open one
# table only. RustFS ignores which role it is, but needs one.
ensure credential storage \
	--s3_access_key_id "$(</secrets/storage-user)" \
	--s3_secret_access_key "$(</secrets/storage-password)" \
	--s3_role_arn arn:aws:iam::000000000000:role/datawell \
	--s3_sts_endpoint http://storage:9000
ensure external_location storage --url s3://datawell --credential_name storage \
	--endpoint http://files:9000 --path_style_access true
ensure catalog main --storage_root s3://datawell/main
ensure_datawell_user
