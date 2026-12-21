#!/bin/sh
# Restore the latest database from Cloud Storage (if there is one), then run
# TradingBud under Litestream so every write is replicated back.
set -eu
mkdir -p "$(dirname "$TRADINGBUD_DB")"
# On Cloud SQL (DB_INSTANCE set) SQLite is only the source of the one-time
# move: restore the last replica for it, and don't replicate any more.
if [ -n "${DB_INSTANCE:-}" ]; then
  if [ -n "${LITESTREAM_BUCKET:-}" ] && [ "${MIGRATE_FROM_SQLITE:-}" = "1" ]; then
    litestream restore -config /etc/litestream.yml -if-db-not-exists -if-replica-exists "$TRADINGBUD_DB" || true
  fi
  exec /app/tradingbud
fi
if [ -n "${LITESTREAM_BUCKET:-}" ]; then
  litestream restore -config /etc/litestream.yml -if-db-not-exists -if-replica-exists "$TRADINGBUD_DB"
  exec litestream replicate -config /etc/litestream.yml -exec /app/tradingbud
fi
exec /app/tradingbud
