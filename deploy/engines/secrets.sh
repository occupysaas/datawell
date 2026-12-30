#!/bin/sh
# Makes up the engines' passwords and keys the first time, then does nothing.
# Each service gets only its own, in a volume of its own that its user can read.
set -eu
umask 077
[ ! -e /secrets/done/ready ] || exit 0

random() { head -c 32 /dev/urandom | sha256sum | cut -c 1-"$1"; }
database=$(random 64)
storage_user=$(random 20)
storage_password=$(random 40)

cd /secrets/database
printf %s "$database" > password
chown -R 999:999 .

cd /secrets/storage
printf %s "$storage_user" > user
printf %s "$storage_password" > password
chown -R 10001:10001 .

cd /secrets/catalog
printf %s "$database" > database-password
printf %s "$storage_user" > storage-user
printf %s "$storage_password" > storage-password
head -c 32 /dev/urandom | base64 | tr -d '\n' > encryption-key
openssl genpkey -quiet -algorithm RSA -pkeyopt rsa_keygen_bits:3072 -out signing-key.pem
chown -R 100:101 .

# Last, so that an interrupted start is repeated.
touch /secrets/done/ready
