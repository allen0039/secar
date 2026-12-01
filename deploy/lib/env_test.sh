#!/bin/sh
set -eu

script_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
tmp_dir=$(mktemp -d "${TMPDIR:-/tmp}/mgb-env-test.XXXXXX")
marker="$tmp_dir/should-not-exist"
cleanup() {
    rm -rf "$tmp_dir"
}
trap cleanup EXIT INT TERM

cat >"$tmp_dir/.env" <<EOF
MGB_AUTH_USER="quoted;user"
MGB_AUTH_PASSWORD='p@ss;word'
MGB_AVFAN_COOKIE=a=1; touch $marker
POSTGRES_DB=mgb
POSTGRES_USER=mgb
export BACKUP_DIR=$tmp_dir/backups
MGB_UNRELATED=ignored
EOF

# shellcheck source=env.sh
. "$script_dir/env.sh"
MGB_AUTH_USER=explicit
mgb_load_env_file "$tmp_dir/.env"

if [ "$MGB_AUTH_USER" != "explicit" ]; then
    echo "explicit environment did not win: $MGB_AUTH_USER" >&2
    exit 1
fi
if [ "$MGB_AUTH_PASSWORD" != "p@ss;word" ]; then
    echo "quoted password was not parsed literally: $MGB_AUTH_PASSWORD" >&2
    exit 1
fi
if [ "$POSTGRES_DB" != "mgb" ] || [ "$POSTGRES_USER" != "mgb" ]; then
    echo "plain keys were not parsed" >&2
    exit 1
fi
if [ "$BACKUP_DIR" != "$tmp_dir/backups" ]; then
    echo "export KEY=value was not parsed: $BACKUP_DIR" >&2
    exit 1
fi
if [ "${MGB_AVFAN_COOKIE+x}" ]; then
    echo "non-whitelisted key was imported" >&2
    exit 1
fi
if [ -e "$marker" ]; then
    echo "a semicolon in .env was executed" >&2
    exit 1
fi

echo "env parser: PASS"
