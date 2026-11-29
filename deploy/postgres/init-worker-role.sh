#!/bin/sh
set -eu

: "${POSTGRES_PASSWORD:?POSTGRES_PASSWORD is required}"
: "${WORKER_DB_PASSWORD:?WORKER_DB_PASSWORD is required}"

if [ "$WORKER_DB_PASSWORD" = "$POSTGRES_PASSWORD" ]; then
    echo "ERROR: WORKER_DB_PASSWORD must differ from POSTGRES_PASSWORD" >&2
    exit 1
fi

psql -v ON_ERROR_STOP=1 --username "$POSTGRES_USER" --dbname "$POSTGRES_DB" \
  -v worker_pw="$WORKER_DB_PASSWORD" <<'SQL'
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'minisca_worker_role') THEN
        CREATE ROLE minisca_worker_role NOLOGIN;
    END IF;
END $$;

SELECT format('CREATE ROLE minisca_worker LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE PASSWORD %L', :'worker_pw')
WHERE NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'minisca_worker') \gexec

SELECT format('ALTER ROLE minisca_worker WITH LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE PASSWORD %L', :'worker_pw') \gexec

GRANT minisca_worker_role TO minisca_worker;
SQL
