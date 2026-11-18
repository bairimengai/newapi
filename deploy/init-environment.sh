#!/bin/sh
set -eu
script_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
output=${1:-"$script_dir/.env"}
if [ -e "$output" ]; then
    echo "Refusing to replace existing environment file: $output" >&2
    exit 1
fi
command -v openssl >/dev/null
umask 077
while IFS= read -r line || [ -n "$line" ]; do
    case "$line" in
        MYSQL_ROOT_PASSWORD=*|MYSQL_PASSWORD=*|REDIS_PASSWORD=*|SESSION_SECRET=*|POSTGRES_PASSWORD=*)
            printf '%s=%s\n' "${line%%=*}" "$(openssl rand -hex 32)" ;;
        *) printf '%s\n' "$line" ;;
    esac
done < "$script_dir/.env.example" > "$output"
printf 'Created %s. Credentials were not printed.\n' "$output"
