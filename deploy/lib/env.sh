#!/bin/sh
# Safe .env reader for the deployment scripts.
#
# This file is sourced by our own scripts, never the .env file itself. Values
# are parsed as data: there is no eval, no command substitution, and no shell
# sourcing, so an unquoted semicolon in a cookie can never execute a command.

# mgb_set_env_default assigns a whitelisted key only when it is not already set
# in the environment. Explicit environment variables always win.
mgb_set_env_default() {
    _mgb_name=$1
    _mgb_value=$2
    case $_mgb_name in
        MGB_AUTH_USER)
            [ "${MGB_AUTH_USER+x}" ] || MGB_AUTH_USER="$_mgb_value"
            ;;
        MGB_AUTH_PASSWORD)
            [ "${MGB_AUTH_PASSWORD+x}" ] || MGB_AUTH_PASSWORD="$_mgb_value"
            ;;
        POSTGRES_PASSWORD)
            [ "${POSTGRES_PASSWORD+x}" ] || POSTGRES_PASSWORD="$_mgb_value"
            ;;
        POSTGRES_DB)
            [ "${POSTGRES_DB+x}" ] || POSTGRES_DB="$_mgb_value"
            ;;
        POSTGRES_USER)
            [ "${POSTGRES_USER+x}" ] || POSTGRES_USER="$_mgb_value"
            ;;
        MGB_DATABASE_URL)
            [ "${MGB_DATABASE_URL+x}" ] || MGB_DATABASE_URL="$_mgb_value"
            ;;
        MGB_DB_HOST)
            [ "${MGB_DB_HOST+x}" ] || MGB_DB_HOST="$_mgb_value"
            ;;
        MGB_COMPOSE_PROJECT)
            [ "${MGB_COMPOSE_PROJECT+x}" ] || MGB_COMPOSE_PROJECT="$_mgb_value"
            ;;
        COMPOSE_FILES)
            [ "${COMPOSE_FILES+x}" ] || COMPOSE_FILES="$_mgb_value"
            ;;
        BACKUP_DIR)
            [ "${BACKUP_DIR+x}" ] || BACKUP_DIR="$_mgb_value"
            ;;
        *)
            ;;
    esac
}

# mgb_load_env_file parses KEY=VALUE lines without sourcing the file.
mgb_load_env_file() {
    _mgb_file=$1
    [ -f "$_mgb_file" ] || return 0
    _mgb_cr=$(printf '\r')
    while IFS= read -r _mgb_line || [ -n "$_mgb_line" ]; do
        _mgb_line=${_mgb_line%"$_mgb_cr"}
        case $_mgb_line in
            ''|\#*)
                continue
                ;;
        esac
        # Tolerate the common `export KEY=value` form.
        case $_mgb_line in
            export\ *) _mgb_line=${_mgb_line#export } ;;
        esac
        # Strip leading whitespace before the key.
        while :; do
            case $_mgb_line in
                ' '*|'	'*) _mgb_line=${_mgb_line#?} ;;
                *) break ;;
            esac
        done
        case $_mgb_line in
            *=*) ;;
            *) continue ;;
        esac
        _mgb_key=${_mgb_line%%=*}
        _mgb_value=${_mgb_line#*=}
        # Keys cannot contain whitespace or quotes; reject anything odd rather
        # than guessing at shell syntax.
        case $_mgb_key in
            *[!A-Za-z0-9_]*|'') continue ;;
        esac
        # Strip only paired surrounding quotes. Unbalanced quotes are kept
        # verbatim; they are data and are never evaluated.
        case $_mgb_value in
            \"*\")
                _mgb_value=${_mgb_value#\"}
                _mgb_value=${_mgb_value%\"}
                ;;
            \'*\')
                _mgb_value=${_mgb_value#\'}
                _mgb_value=${_mgb_value%\'}
                ;;
        esac
        mgb_set_env_default "$_mgb_key" "$_mgb_value"
    done <"$_mgb_file"
}
