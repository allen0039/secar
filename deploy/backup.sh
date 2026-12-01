#!/bin/sh
set -eu
umask 077

script_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
root_dir=$(CDPATH= cd -- "$script_dir/.." && pwd)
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

# A backup taken from an external PostgreSQL server would silently omit data.
# Refuse instead of pretending the Compose stack is backed up.
if [ -n "${MGB_DATABASE_URL:-}" ]; then
    echo "MGB_DATABASE_URL points at an external PostgreSQL server; use that server's own backup mechanism" >&2
    exit 1
fi
if [ -n "${MGB_DB_HOST:-}" ] && [ "${MGB_DB_HOST}" != "postgres" ]; then
    echo "MGB_DB_HOST=${MGB_DB_HOST} is not the Compose postgres service; use the external database's own backup mechanism" >&2
    exit 1
fi

compose_files=${COMPOSE_FILES:-"compose.yaml"}
compose="docker compose"
for compose_file in $compose_files; do
    compose="$compose -f $compose_file"
done

db_name=${POSTGRES_DB:-mgb}
db_user=${POSTGRES_USER:-mgb}
backup_root=${BACKUP_DIR:-"$root_dir/backups"}
timestamp=$(date -u +%Y%m%dT%H%M%SZ)
bundle_name="mgb-light-$timestamp"
bundle_dir="$backup_root/$bundle_name"
archive="$backup_root/$bundle_name.tar.gz"
tmp_archive="$archive.tmp.$$"

mkdir -p "$backup_root" "$bundle_dir"
chmod 700 "$backup_root" "$bundle_dir"

cleanup() {
    rm -f "$tmp_archive"
    rm -rf "$bundle_dir"
}
trap cleanup EXIT INT TERM

echo "dumping PostgreSQL database $db_name with pg_dump -Fc"
$compose exec -T -e PGPASSWORD="$POSTGRES_PASSWORD" postgres \
    pg_dump -U "$db_user" -d "$db_name" -Fc --no-owner --no-privileges \
    >"$bundle_dir/database.dump"
chmod 600 "$bundle_dir/database.dump"

echo "exporting master.key from the mgbd data volume"
if ! $compose exec -T mgbd sh -c 'test -f /data/master.key' 2>/dev/null; then
    echo "master.key not found in the mgbd data volume; refusing to write an unrestorable backup" >&2
    exit 1
fi
$compose exec -T mgbd sh -c 'cat /data/master.key' >"$bundle_dir/master.key"
chmod 600 "$bundle_dir/master.key"
if [ ! -s "$bundle_dir/master.key" ]; then
    echo "master.key export is empty; refusing to continue" >&2
    exit 1
fi

has_covers=0
if $compose exec -T mgbd sh -c 'test -d /data/covers && [ -n "$(ls -A /data/covers 2>/dev/null)" ]' 2>/dev/null; then
    echo "archiving cover images from the mgbd data volume"
    $compose exec -T mgbd tar -C /data -czf - covers >"$bundle_dir/covers.tar.gz"
    if [ ! -s "$bundle_dir/covers.tar.gz" ]; then
        echo "cover archive is empty; refusing to continue" >&2
        exit 1
    fi
    chmod 600 "$bundle_dir/covers.tar.gz"
    has_covers=1
fi

pg_version=$($compose exec -T -e PGPASSWORD="$POSTGRES_PASSWORD" postgres \
    psql -U "$db_user" -d "$db_name" -tAc 'SHOW server_version' | tr -d '\r')
mgbd_version=$($compose exec -T mgbd mgbd doctor 2>/dev/null | sed -n 's/^\[OK  \] migrations: //p' || true)

contents="database.dump master.key manifest.txt SHA256SUMS"
if [ "$has_covers" -eq 1 ]; then
    contents="database.dump master.key covers.tar.gz manifest.txt SHA256SUMS"
fi

{
    echo "created_at=$timestamp"
    echo "compose_project=${MGB_COMPOSE_PROJECT:-mgb-light}"
    echo "database=$db_name"
    echo "postgres_version=$pg_version"
    echo "mgbd_migration=${mgbd_version:-unknown}"
    echo "format=pg_dump -Fc"
    echo "contents=$contents"
    echo "covers=$has_covers"
} >"$bundle_dir/manifest.txt"
chmod 600 "$bundle_dir/manifest.txt"

(
    cd "$bundle_dir"
    files="database.dump master.key manifest.txt"
    if [ "$has_covers" -eq 1 ]; then
        files="$files covers.tar.gz"
    fi
    # shellcheck disable=SC2086
    if command -v sha256sum >/dev/null 2>&1; then
        sha256sum $files >SHA256SUMS
    else
        shasum -a 256 $files >SHA256SUMS
    fi
)
chmod 600 "$bundle_dir/SHA256SUMS"

tar -C "$backup_root" -czf "$tmp_archive" "$bundle_name"
mv "$tmp_archive" "$archive"
chmod 600 "$archive"
# The staging tree holds plaintext master.key and database.dump; never leave it
# behind after the compressed archive has been written.
rm -rf "$bundle_dir"

if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$archive" >"$archive.sha256"
else
    shasum -a 256 "$archive" >"$archive.sha256"
fi
chmod 600 "$archive.sha256"

echo "backup: $archive"
echo "checksum: $archive.sha256"
echo "the archive contains master.key; store it as a secret"
