#!/bin/sh
set -eu
cd "$(dirname "$0")"
if [ -f private/compose.logs.lock.json ]; then
    set -- -f private/compose.logs.lock.json "$@"
fi
exec docker compose --project-directory "$PWD" --env-file private/pilot.env -p nanoflare-pilot -f private/compose.lock.json "$@"
