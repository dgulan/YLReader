#!/bin/sh
# Official PostgreSQL initdb hook; runs only in the new volume. Never retrofit an existing database.
set -eu
for secret in "$YLREADER_MIGRATOR_PASSWORD" "$YLREADER_APP_PASSWORD"; do
  case "$secret" in ''|*[!a-zA-Z0-9_-]*) echo 'Invalid generated database secret' >&2; exit 1;; esac
  test "${#secret}" -ge 24 || { echo 'Database secret too short' >&2; exit 1;; }
done
psql -X -v ON_ERROR_STOP=1 --username "$POSTGRES_USER" --dbname "$POSTGRES_DB" \
  -v "m=$YLREADER_MIGRATOR_PASSWORD" -v "a=$YLREADER_APP_PASSWORD" -v "db=$POSTGRES_DB" <<'SQL'
CREATE ROLE ylreader_migrator LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOINHERIT PASSWORD :'m';
CREATE ROLE ylreader_app LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOINHERIT PASSWORD :'a';
REVOKE ALL ON DATABASE :"db" FROM PUBLIC;
GRANT CONNECT ON DATABASE :"db" TO ylreader_app;
ALTER DATABASE :"db" OWNER TO ylreader_migrator;
SQL
