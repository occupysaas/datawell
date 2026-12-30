#!/bin/bash
# Reads the catalog's secrets into its environment, then runs a command.
set -euo pipefail
export UC_HIBERNATE_CONNECTION_PASSWORD UC_SERVER_CREDENTIAL_ENCRYPTION_KEY
UC_HIBERNATE_CONNECTION_PASSWORD=$(</secrets/database-password)
UC_SERVER_CREDENTIAL_ENCRYPTION_KEY=$(</secrets/encryption-key)
exec "$@"
