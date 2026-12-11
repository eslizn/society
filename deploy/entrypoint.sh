#!/bin/sh
set -eu

# Fly volumes are mounted root-owned, so prepare the SQLite directory before
# dropping privileges to the unprivileged application user.
mkdir -p /data
chown -R app:app /data

su-exec app /app/app migrate --force

# supervisord opens the container's stdout for child logging and drops each
# program to the `app` user; the application processes never run as root.
exec "$@"
