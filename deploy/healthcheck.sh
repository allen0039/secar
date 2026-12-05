#!/bin/sh
set -eu

url="${MGB_HEALTHCHECK_URL:-http://127.0.0.1:8080/internal/healthz}"

if [ -n "${MGB_AUTH_USER:-}" ] && [ -n "${MGB_AUTH_PASSWORD:-}" ]; then
    # Pass credentials through stdin so they never appear in the container's
    # process list. Backslashes and double quotes must be escaped for curl's
    # config syntax.
    credential=$(printf '%s:%s' "$MGB_AUTH_USER" "$MGB_AUTH_PASSWORD" |
        sed -e 's/\\/\\\\/g' -e 's/"/\\"/g')
    # The pipeline's left side is the shell's builtin printf, so the password
    # is not part of any external process command line.
    # Do not use `exec` here: the pipeline's last stage would keep the
    # healthcheck's original stdin (often /dev/null) instead of the pipe, so
    # curl would read an empty config and send no credentials.
    printf 'user = "%s"\n' "$credential" |
        curl --fail --silent --show-error --max-time 4 -K - --output /dev/null "$url"
    exit $?
fi

exec curl --fail --silent --show-error --max-time 4 \
    --output /dev/null \
    "$url"
