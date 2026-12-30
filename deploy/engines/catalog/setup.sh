#!/bin/bash
# Tells the catalog about the storage and creates the first catalog, "main".
# It runs at every start and leaves alone what is already there.
set -euo pipefail
server=http://catalog:8080
token=$(bin/uc-admin-token)
uc() { bin/uc --server "$server" --auth_token "$token" --output json "$@" 2>&1; }

# The command exits with 0 even if it refuses its arguments, so only an answer
# that has the name counts.
ensure() { # ensure <kind> <name> <options to create it>
	local kind=$1 name=$2 answer
	shift 2
	answer=$(uc "$kind" get --name "$name") || true
	if grep -q "\"name\":\"$name\"" <<<"$answer"; then return; fi
	answer=$(uc "$kind" create --name "$name" "$@") || true
	if grep -q "\"name\":\"$name\"" <<<"$answer"; then
		echo "created $kind $name"
		return
	fi
	echo "Could not create $kind $name:" >&2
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
