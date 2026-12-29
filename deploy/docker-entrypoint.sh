#!/bin/bash
# Container entrypoint.
# Started as root (default): make the data and config directories writable
# for the unprivileged "checker" user (bind-mounted host directories are
# usually owned by root), then drop privileges and run the server.
# Started with an explicit non-root --user: just run the server.
set -euo pipefail

DATA_DIR="${DATA_DIR:-/data}"
CONFIG_DIR="${CONFIG_DIR:-/config}"

if [ "$(id -u)" = "0" ]; then
  for dir in "$DATA_DIR" "$CONFIG_DIR"; do
    mkdir -p "$dir" 2>/dev/null || true
    if [ "$(stat -c %u "$dir")" != "$(id -u checker)" ]; then
      # a read-only mount cannot be changed: the server reports it clearly
      chown -R checker:checker "$dir" 2>/dev/null || true
    fi
  done
  exec su-exec checker:checker /usr/local/bin/checker "$@"
fi

exec /usr/local/bin/checker "$@"
