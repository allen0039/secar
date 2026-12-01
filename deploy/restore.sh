#!/bin/sh
set -eu

if [ "$#" -ne 1 ]; then
    echo "usage: RESTORE_CONFIRM=replace-mgb-data $0 <backup.tar.gz>" >&2
    exit 2
fi

if [ "${RESTORE_CONFIRM:-}" != "replace-mgb-data" ]; then
    echo "set RESTORE_CONFIRM=replace-mgb-data to replace the current database and data volume" >&2
    exit 1
fi

archive=$1
if [ ! -f "$archive" ]; then
    echo "backup not found: $archive" >&2
    exit 1
fi

script_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
root_dir=$(CDPATH= cd -- "$script_dir/.." && pwd)
# Resolve the archive before changing directories so callers may pass a path
# relative to the directory they invoked the script from.
case $archive in
    /*) ;;
    *) archive=$(CDPATH= cd -- "$(dirname -- "$archive")" && pwd)/$(basename -- "$archive") ;;
esac
cd "$root_dir"

if [ -f .env ]; then
    # shellcheck source=lib/env.sh
    . "$script_dir/lib/env.sh"
    mgb_load_env_file "$root_dir/.env"
fi

if [ -z "${MGB_AUTH_USER:-}" ] || [ -z "${MGB_AUTH_PASSWORD:-}" ]; then
    echo "missing Docker credentials (MGB_AUTH_USER / MGB_AUTH_PASSWORD)" >&2
    exit 1
fi
if [ -z "${POSTGRES_PASSWORD:-}" ]; then
    echo "missing POSTGRES_PASSWORD; run this script from the deployment directory with a complete .env" >&2
    exit 1
fi
if [ -n "${MGB_DATABASE_URL:-}" ]; then
    echo "MGB_DATABASE_URL points at an external PostgreSQL server; this script only restores the Compose stack" >&2
    exit 1
fi
# A restore drops and recreates the database. If MGB_DB_HOST names anything
# other than the Compose service, that destructive step could hit an external
# server, so refuse before unpacking the archive or stopping mgbd.
if [ -n "${MGB_DB_HOST:-}" ] && [ "${MGB_DB_HOST}" != "postgres" ]; then
    echo "MGB_DB_HOST=${MGB_DB_HOST} is not the Compose postgres service; this script only restores the Compose stack" >&2
    exit 1
fi

compose_files=${COMPOSE_FILES:-"compose.yaml"}
compose="docker compose"
for compose_file in $compose_files; do
    compose="$compose -f $compose_file"
done

db_name=${POSTGRES_DB:-mgb}
db_user=${POSTGRES_USER:-mgb}

echo "verifying archive"
if [ -f "$archive.sha256" ]; then
    expected=$(cut -d ' ' -f 1 "$archive.sha256")
    if command -v sha256sum >/dev/null 2>&1; then
        actual=$(sha256sum "$archive" | cut -d ' ' -f 1)
    else
        actual=$(shasum -a 256 "$archive" | cut -d ' ' -f 1)
    fi
    if [ "$expected" != "$actual" ]; then
        echo "backup checksum mismatch for $archive" >&2
        exit 1
    fi
fi
if ! tar -tzf "$archive" >/dev/null 2>&1; then
    echo "invalid gzip tar archive: $archive" >&2
    exit 1
fi

work_dir=$(mktemp -d "${TMPDIR:-/tmp}/mgb-restore.XXXXXX")
cleanup() {
    rm -rf "$work_dir"
}
trap cleanup EXIT INT TERM
tar -C "$work_dir" -xzf "$archive"
bundle_dir=$(find "$work_dir" -mindepth 1 -maxdepth 1 -type d | head -1)
if [ -z "$bundle_dir" ] || [ ! -f "$bundle_dir/database.dump" ] || [ ! -f "$bundle_dir/master.key" ]; then
    echo "backup is missing database.dump or master.key" >&2
    exit 1
fi
(
    cd "$bundle_dir"
    if [ -f SHA256SUMS ]; then
        if command -v sha256sum >/dev/null 2>&1; then
            sha256sum -c SHA256SUMS >/dev/null
        else
            shasum -a 256 -c SHA256SUMS >/dev/null
        fi
    fi
)

echo "stopping mgbd to avoid concurrent writes during restore"
$compose stop mgbd >/dev/null

echo "recreating database $db_name"
$compose exec -T -e PGPASSWORD="$POSTGRES_PASSWORD" postgres \
    psql -U "$db_user" -d postgres -v ON_ERROR_STOP=1 -c \
    "SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = '$db_name' AND pid <> pg_backend_pid();" \
    >/dev/null
$compose exec -T -e PGPASSWORD="$POSTGRES_PASSWORD" postgres \
    dropdb -U "$db_user" --force --if-exists "$db_name"
$compose exec -T -e PGPASSWORD="$POSTGRES_PASSWORD" postgres \
    createdb -U "$db_user" -O "$db_user" "$db_name"

echo "restoring database.dump with pg_restore"
$compose exec -T -e PGPASSWORD="$POSTGRES_PASSWORD" postgres \
    pg_restore -U "$db_user" -d "$db_name" --no-owner --no-privileges <"$bundle_dir/database.dump"

echo "restoring master.key into the mgbd data volume"
$compose run --rm --no-deps -T \
    --entrypoint /bin/sh mgbd -c 'umask 077; cat >/data/master.key; chmod 600 /data/master.key' \
    <"$bundle_dir/master.key"

if [ -f "$bundle_dir/covers.tar.gz" ]; then
    echo "restoring cover images into the mgbd data volume"
    $compose run --rm --no-deps -T \
        --entrypoint /bin/sh mgbd -c 'tar -xzf - -C /data' \
        <"$bundle_dir/covers.tar.gz"
fi

echo "starting mgbd and waiting for health"
$compose up -d mgbd >/dev/null
state="unknown"
waited=0
while [ "$waited" -lt 90 ]; do
    state=$($compose ps --format json mgbd 2>/dev/null | sed -n 's/.*"Health": *"\([^"]*\)".*/\1/p' | head -1)
    if [ "$state" = "healthy" ]; then
        break
    fi
    sleep 3
    waited=$((waited + 3))
done

if [ "$state" != "healthy" ]; then
    echo "mgbd did not become healthy within 90s (last state: $state)" >&2
    exit 1
fi

echo "restored: $archive"
echo "post-restore table counts:"
$compose exec -T -e PGPASSWORD="$POSTGRES_PASSWORD" postgres \
    psql -U "$db_user" -d "$db_name" -tAc "SELECT 'movies='||count(*) FROM movies"
$compose exec -T -e PGPASSWORD="$POSTGRES_PASSWORD" postgres \
    psql -U "$db_user" -d "$db_name" -tAc "SELECT 'resources='||count(*) FROM resources"
$compose exec -T -e PGPASSWORD="$POSTGRES_PASSWORD" postgres \
    psql -U "$db_user" -d "$db_name" -tAc "SELECT 'settings='||count(*) FROM settings"
echo "mgbd health: $state"
