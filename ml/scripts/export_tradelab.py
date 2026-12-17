"""One-off export of TradeLab history to Parquet for TradingBud training.

Reads the local TradeLab SQL Server copy (Windows auth) and writes
ml/data/*.parquet (git-ignored), ready to upload to GCS / BigQuery.

Never exports the users table: it holds broker credentials.

    pip install -e .[export]
    python scripts/export_tradelab.py --epic US100 --epic US500
"""

from __future__ import annotations

import argparse
from pathlib import Path

import pandas as pd
import pyodbc

CONN = (
    "DRIVER={ODBC Driver 17 for SQL Server};SERVER=localhost;DATABASE=trading;"
    "Trusted_Connection=yes;TrustServerCertificate=yes"
)

# Explicit column lists: nothing user- or credential-related leaves the database.
TRADE_COLUMNS = """trade_id, instrument, direction, size, entry_price, entry_time, exit_price,
    exit_time, exit_reason, profit_loss, ml_approved, ml_confidence, ml_model_version,
    entry_reason, entry_ema9, entry_ema21, entry_ema50, entry_rsi, entry_atr, entry_adx,
    entry_macd_histogram, entry_bb_width, entry_volume_ratio, max_profit_reached,
    max_drawdown, dca_group_id, dca_entry_number"""


def main() -> None:
    ap = argparse.ArgumentParser()
    ap.add_argument("--epic", action="append", required=True)
    ap.add_argument("--out", default=str(Path(__file__).resolve().parents[1] / "data"))
    args = ap.parse_args()
    out = Path(args.out)
    out.mkdir(parents=True, exist_ok=True)
    marks = ",".join("?" * len(args.epic))

    with pyodbc.connect(CONN, readonly=True) as cn:
        candles = pd.read_sql(
            "SELECT epic, resolution, timestamp AS ts, open_price AS [open], high_price AS high, "
            f"low_price AS low, close_price AS [close], volume FROM historical_candles "
            f"WHERE epic IN ({marks}) ORDER BY epic, resolution, timestamp",
            cn, params=args.epic,
        )
        trades = pd.read_sql(
            f"SELECT {TRADE_COLUMNS} FROM trades WHERE instrument IN ({marks}) ORDER BY entry_time",
            cn, params=args.epic,
        )

    candles.to_parquet(out / "candles.parquet", index=False)
    trades.to_parquet(out / "live_trades.parquet", index=False)
    print(f"candles: {len(candles):,} rows, live trades: {len(trades):,} rows -> {out}")


if __name__ == "__main__":
    main()
