#!/bin/sh
# Restore the latest database from Cloud Storage (if there is one), then run
# TradingBud under Litestream so every write is replicated back.
set -eu
mkdir -p "$(dirname "$TRADINGBUD_DB")"
if [ -n "${LITESTREAM_BUCKET:-}" ]; then
  litestream restore -config /etc/litestream.yml -if-db-not-exists -if-replica-exists "$TRADINGBUD_DB"
  exec litestream replicate -config /etc/litestream.yml -exec /app/tradingbud
fi
exec /app/tradingbud
