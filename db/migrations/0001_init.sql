-- TradingBud initial schema (PostgreSQL 16).
-- Every user-owned row carries user_id. Broker credentials are NEVER stored
-- here: broker_accounts.secret_ref names a Secret Manager secret.

CREATE TABLE users (
    user_id      BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    email        TEXT NOT NULL UNIQUE,
    display_name TEXT,
    role         TEXT NOT NULL DEFAULT 'trader' CHECK (role IN ('admin', 'trader', 'viewer')),
    is_active    BOOLEAN NOT NULL DEFAULT TRUE,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE broker_accounts (
    account_id   BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id      BIGINT NOT NULL REFERENCES users(user_id),
    broker       TEXT NOT NULL DEFAULT 'capital.com',
    is_demo      BOOLEAN NOT NULL DEFAULT TRUE,
    secret_ref   TEXT NOT NULL,            -- e.g. projects/p/secrets/capital-user-7/versions/latest
    max_risk_per_trade NUMERIC(12,2) NOT NULL,
    max_daily_loss     NUMERIC(12,2) NOT NULL,
    trading_enabled    BOOLEAN NOT NULL DEFAULT FALSE,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE instruments (
    epic        TEXT PRIMARY KEY,          -- Capital.com epic, e.g. US100
    name        TEXT NOT NULL,
    point_value NUMERIC(18,8) NOT NULL,
    is_active   BOOLEAN NOT NULL DEFAULT TRUE
);

CREATE TABLE candles (
    epic       TEXT NOT NULL REFERENCES instruments(epic),
    resolution TEXT NOT NULL,              -- MINUTE_15, HOUR, HOUR_4, DAY
    ts         TIMESTAMPTZ NOT NULL,
    open       NUMERIC(18,6) NOT NULL,
    high       NUMERIC(18,6) NOT NULL,
    low        NUMERIC(18,6) NOT NULL,
    close      NUMERIC(18,6) NOT NULL,
    volume     NUMERIC(20,2),
    PRIMARY KEY (epic, resolution, ts)
);

-- Model registry mirror: Vertex AI holds the artifacts, this table holds
-- which version is champion and the metrics it was promoted on.
CREATE TABLE models (
    model_id     BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    kind         TEXT NOT NULL CHECK (kind IN ('ml', 'llm')),
    name         TEXT NOT NULL,
    version      TEXT NOT NULL,
    epic         TEXT REFERENCES instruments(epic),
    artifact_uri TEXT,                     -- Vertex AI model resource or GCS path
    status       TEXT NOT NULL DEFAULT 'candidate'
                 CHECK (status IN ('candidate', 'shadow', 'champion', 'retired')),
    metrics      JSONB NOT NULL DEFAULT '{}',  -- auc, precision, f1, profit factor, test window
    params       JSONB NOT NULL DEFAULT '{}',  -- thresholds and hyperparameters
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    promoted_at  TIMESTAMPTZ,
    UNIQUE (name, version)
);

-- One row per candidate setup on a candle close.
CREATE TABLE signals (
    signal_id  BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    epic       TEXT NOT NULL REFERENCES instruments(epic),
    ts         TIMESTAMPTZ NOT NULL,
    direction  TEXT NOT NULL CHECK (direction IN ('LONG', 'SHORT')),
    event_type TEXT NOT NULL,
    features   JSONB NOT NULL,             -- indicator snapshot used by both models
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Both models judge every signal; this is how the LLM challenger is scored
-- against the ML champion on identical inputs.
CREATE TABLE decisions (
    decision_id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    signal_id   BIGINT NOT NULL REFERENCES signals(signal_id),
    model_id    BIGINT NOT NULL REFERENCES models(model_id),
    verdict     TEXT NOT NULL CHECK (verdict IN ('TAKE', 'SKIP', 'EXIT', 'HOLD')),
    score       NUMERIC(6,4),
    reasoning   TEXT,
    is_acting   BOOLEAN NOT NULL,          -- false = shadow decision, logged only
    outcome_r   NUMERIC(8,3),              -- backfilled once the trade or counterfactual resolves
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE trades (
    trade_id        BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id         BIGINT NOT NULL REFERENCES users(user_id),
    account_id      BIGINT NOT NULL REFERENCES broker_accounts(account_id),
    decision_id     BIGINT REFERENCES decisions(decision_id),
    epic            TEXT NOT NULL REFERENCES instruments(epic),
    direction       TEXT NOT NULL CHECK (direction IN ('LONG', 'SHORT')),
    size            NUMERIC(18,6) NOT NULL,
    entry_price     NUMERIC(18,6),
    stop_price      NUMERIC(18,6) NOT NULL,  -- every position has a broker-side stop
    target_price    NUMERIC(18,6),
    exit_price      NUMERIC(18,6),
    exit_reason     TEXT,
    pnl             NUMERIC(14,2),
    pnl_r           NUMERIC(8,3),            -- P&L in R, comparable across sizes
    broker_deal_id  TEXT UNIQUE,
    idempotency_key TEXT NOT NULL UNIQUE,    -- prevents duplicate orders on retries
    status          TEXT NOT NULL DEFAULT 'PENDING'
                    CHECK (status IN ('PENDING', 'OPEN', 'CLOSED', 'REJECTED')),
    opened_at       TIMESTAMPTZ,
    closed_at       TIMESTAMPTZ,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX trades_user_status ON trades (user_id, status);

-- Append-only record of every automated or human action, including
-- LLM tool calls and proposed model changes.
CREATE TABLE audit_log (
    audit_id   BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id    BIGINT REFERENCES users(user_id),
    actor      TEXT NOT NULL,              -- 'worker', 'llm:<model>', 'user:<id>'
    action     TEXT NOT NULL,
    detail     JSONB NOT NULL DEFAULT '{}',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
