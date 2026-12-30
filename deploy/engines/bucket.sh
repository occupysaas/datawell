#!/bin/sh
# Creates the bucket that holds every table, if it isn't there yet.
set -eu
curl -sS -o /tmp/answer -w '%{http_code}' --retry 30 --retry-delay 1 --retry-all-errors \
	--config - -X PUT http://storage:9000/datawell > /tmp/status <<EOF
aws-sigv4 = "aws:amz:us-east-1:s3"
user = "$(cat /secrets/user):$(cat /secrets/password)"
EOF
case $(cat /tmp/status) in
	200 | 409) ;;
	*) echo "Creating the bucket failed with $(cat /tmp/status):" >&2; cat /tmp/answer >&2; exit 1 ;;
esac
