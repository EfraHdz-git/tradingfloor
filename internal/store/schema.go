package store

// migrations are applied in order, once each, and never edited after release:
// a schema change is a new entry at the end.
//
// The schema is multi-user from the start even though TradingFloor begins with a
// single owner. People join only through an expiring invite code and sign in
// with a passkey; there are no passwords. Every user-owned row carries user_id.
// Broker credentials are never stored here: broker_accounts.secret_ref names a
// Secret Manager secret. Flexible per-user data goes in settings (key/value
// JSON) or in a row's meta JSON column, so new features rarely need a migration.
var migrations = []string{
	// 1: identity, access, trading records, audit.
	`
CREATE TABLE users (
    id           TEXT PRIMARY KEY,                 -- random id, e.g. usr_...
    display_name TEXT NOT NULL,
    role         TEXT NOT NULL DEFAULT 'member' CHECK (role IN ('owner', 'member')),
    status       TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'disabled')),
    meta         TEXT NOT NULL DEFAULT '{}',       -- JSON
    created_at   INTEGER NOT NULL                  -- unix seconds
);

-- Invite codes: the only way in. Only a hash of the code is stored.
CREATE TABLE invites (
    code_hash  TEXT PRIMARY KEY,
    created_by TEXT REFERENCES users(id),          -- NULL for the bootstrap invite
    role       TEXT NOT NULL DEFAULT 'member' CHECK (role IN ('owner', 'member')),
    note       TEXT,
    max_uses   INTEGER NOT NULL DEFAULT 1,
    uses       INTEGER NOT NULL DEFAULT 0,
    expires_at INTEGER NOT NULL,
    revoked_at INTEGER,
    created_at INTEGER NOT NULL
);
CREATE TABLE invite_redemptions (
    code_hash   TEXT NOT NULL REFERENCES invites(code_hash),
    user_id     TEXT NOT NULL REFERENCES users(id),
    redeemed_at INTEGER NOT NULL,
    PRIMARY KEY (code_hash, user_id)
);

-- WebAuthn passkeys (several per user: phone, laptop, security key).
CREATE TABLE passkeys (
    credential_id TEXT PRIMARY KEY,                -- base64url
    user_id       TEXT NOT NULL REFERENCES users(id),
    public_key    BLOB NOT NULL,
    sign_count    INTEGER NOT NULL DEFAULT 0,
    transports    TEXT NOT NULL DEFAULT '[]',      -- JSON
    label         TEXT,
    created_at    INTEGER NOT NULL,
    last_used_at  INTEGER
);
CREATE INDEX passkeys_user ON passkeys(user_id);

-- OAuth 2.1 for MCP clients (Claude, ChatGPT): dynamic client registration and
-- rotating tokens. Only token hashes are stored.
CREATE TABLE oauth_clients (
    client_id     TEXT PRIMARY KEY,
    name          TEXT,
    redirect_uris TEXT NOT NULL,                   -- JSON array
    created_at    INTEGER NOT NULL
);
CREATE TABLE oauth_tokens (
    token_hash TEXT PRIMARY KEY,
    kind       TEXT NOT NULL CHECK (kind IN ('code', 'access', 'refresh')),
    user_id    TEXT NOT NULL REFERENCES users(id),
    client_id  TEXT NOT NULL REFERENCES oauth_clients(client_id),
    family_id  TEXT NOT NULL,                      -- refresh-token rotation family
    meta       TEXT NOT NULL DEFAULT '{}',         -- JSON: PKCE challenge, scopes
    expires_at INTEGER NOT NULL,
    used_at    INTEGER,
    revoked_at INTEGER,
    created_at INTEGER NOT NULL
);
CREATE INDEX oauth_tokens_user ON oauth_tokens(user_id);

-- A user's broker connections. Credentials live in Secret Manager.
CREATE TABLE broker_accounts (
    id          TEXT PRIMARY KEY,
    user_id     TEXT NOT NULL REFERENCES users(id),
    broker      TEXT NOT NULL DEFAULT 'capital.com',
    environment TEXT NOT NULL DEFAULT 'demo' CHECK (environment IN ('demo', 'live')),
    label       TEXT,
    secret_ref  TEXT NOT NULL,                     -- Secret Manager resource or env prefix
    is_default  INTEGER NOT NULL DEFAULT 0,
    meta        TEXT NOT NULL DEFAULT '{}',
    created_at  INTEGER NOT NULL
);
CREATE INDEX broker_accounts_user ON broker_accounts(user_id);

-- Per-user settings as JSON values: limits, alert channel, preferences.
CREATE TABLE settings (
    user_id    TEXT NOT NULL REFERENCES users(id),
    key        TEXT NOT NULL,
    value      TEXT NOT NULL,                      -- JSON
    updated_at INTEGER NOT NULL,
    PRIMARY KEY (user_id, key)
);

-- Trades as seen at the broker, enriched with how they were placed.
CREATE TABLE trades (
    id                TEXT PRIMARY KEY,
    user_id           TEXT NOT NULL REFERENCES users(id),
    broker_account_id TEXT NOT NULL REFERENCES broker_accounts(id),
    deal_id           TEXT,                        -- broker's position/deal id
    epic              TEXT NOT NULL,
    direction         TEXT NOT NULL CHECK (direction IN ('BUY', 'SELL')),
    size              REAL NOT NULL,
    entry_price       REAL,
    entry_at          INTEGER,
    exit_price        REAL,
    exit_at           INTEGER,
    stop_level        REAL,
    pnl               REAL,
    currency          TEXT,
    status            TEXT NOT NULL CHECK (status IN ('pending', 'open', 'closed', 'rejected')),
    source            TEXT NOT NULL DEFAULT 'mcp', -- mcp or platform (placed outside TradingFloor)
    meta              TEXT NOT NULL DEFAULT '{}',
    created_at        INTEGER NOT NULL,
    UNIQUE (broker_account_id, deal_id)
);
CREATE INDEX trades_user_status ON trades(user_id, status);

-- Alerts evaluated by the monitor.
CREATE TABLE alerts (
    id          TEXT PRIMARY KEY,
    user_id     TEXT NOT NULL REFERENCES users(id),
    trade_id    TEXT REFERENCES trades(id),
    deal_id     TEXT,
    kind        TEXT NOT NULL,                     -- profit_pct, loss_pct, price_above, price_below
    threshold   REAL NOT NULL,
    status      TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'fired', 'cancelled')),
    fired_at    INTEGER,
    meta        TEXT NOT NULL DEFAULT '{}',
    created_at  INTEGER NOT NULL
);
CREATE INDEX alerts_active ON alerts(status, user_id);

-- Pending actions awaiting the user's passkey (place, close, stops).
CREATE TABLE approvals (
    id             TEXT PRIMARY KEY,
    user_id        TEXT NOT NULL REFERENCES users(id),
    action         TEXT NOT NULL,
    payload        TEXT NOT NULL,                  -- JSON of the exact action shown
    payload_digest TEXT NOT NULL,                  -- bound into the passkey challenge
    status         TEXT NOT NULL DEFAULT 'pending'
                   CHECK (status IN ('pending', 'approved', 'denied', 'expired', 'executed', 'failed')),
    result         TEXT,                           -- JSON
    expires_at     INTEGER NOT NULL,
    decided_at     INTEGER,
    created_at     INTEGER NOT NULL
);
CREATE INDEX approvals_user ON approvals(user_id, status);

-- Append-only, hash-chained audit log.
CREATE TABLE audit_log (
    seq        INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id    TEXT,
    actor      TEXT NOT NULL,                      -- user:<id>, mcp:<client>, monitor
    action     TEXT NOT NULL,
    detail     TEXT NOT NULL DEFAULT '{}',         -- JSON
    prev_hash  TEXT NOT NULL,
    hash       TEXT NOT NULL,
    created_at INTEGER NOT NULL
);
`,
	// 2: full passkey credentials and browser sessions for the sign-in pages.
	`
ALTER TABLE passkeys ADD COLUMN credential_json TEXT NOT NULL DEFAULT '{}';
CREATE TABLE web_sessions (
    token_hash TEXT PRIMARY KEY,
    user_id    TEXT NOT NULL REFERENCES users(id),
    expires_at INTEGER NOT NULL,
    created_at INTEGER NOT NULL
);
`,
	// 3: users' broker credentials, encrypted in the database (sealer package);
	// secret_ref = 'db' for rows that use it.
	`
ALTER TABLE broker_accounts ADD COLUMN credentials_enc TEXT;
ALTER TABLE broker_accounts ADD COLUMN updated_at INTEGER;
`,
	// 4: MCP Events subscriptions (webhooks to ChatGPT and other clients).
	`
CREATE TABLE event_subs (
    id         TEXT PRIMARY KEY,
    user_id    TEXT NOT NULL REFERENCES users(id),
    name       TEXT NOT NULL,
    arguments  TEXT NOT NULL DEFAULT '{}',
    url        TEXT NOT NULL,
    secret     TEXT NOT NULL,
    old_secret TEXT NOT NULL DEFAULT '',
    expires_at INTEGER NOT NULL,
    created_at INTEGER NOT NULL
);
CREATE INDEX event_subs_user ON event_subs(user_id, expires_at);
`,
	// 5: every update sent to the user's assistant, readable later (get_updates).
	`
CREATE TABLE updates (
    id         TEXT PRIMARY KEY,
    user_id    TEXT NOT NULL REFERENCES users(id),
    kind       TEXT NOT NULL,
    data       TEXT NOT NULL,                      -- JSON
    delivered  INTEGER NOT NULL DEFAULT 0,         -- destinations that accepted it
    created_at INTEGER NOT NULL
);
CREATE INDEX updates_user_time ON updates(user_id, created_at);
`,
	// 6: one-time codes to add a passkey on another device of the same person.
	`
CREATE TABLE device_links (
    code_hash  TEXT PRIMARY KEY,
    user_id    TEXT NOT NULL REFERENCES users(id),
    expires_at INTEGER NOT NULL,
    used_at    INTEGER,
    created_at INTEGER NOT NULL
);
ALTER TABLE passkeys ADD COLUMN device_hint TEXT;
`,
	// 7: access requests: people who connect without an invite get a pending
	// account (their passkey) that the owner approves or rejects.
	`
CREATE TABLE access_requests (
    user_id    TEXT PRIMARY KEY REFERENCES users(id),
    name       TEXT NOT NULL,
    email      TEXT NOT NULL,
    note       TEXT NOT NULL DEFAULT '',
    status     TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'approved', 'rejected')),
    decided_at INTEGER,
    created_at INTEGER NOT NULL
);
CREATE INDEX access_requests_status ON access_requests(status, created_at);
`,
	// 8: shadow AI trader (round 17): every decision and its simulated trade.
	`
CREATE TABLE shadow_trades (
    id            TEXT PRIMARY KEY,
    run_id        TEXT NOT NULL,
    arm           TEXT NOT NULL CHECK (arm IN ('agent', 'control')),
    epic          TEXT NOT NULL,
    action        TEXT NOT NULL CHECK (action IN ('BUY', 'SELL', 'NONE')),
    entry         REAL,
    stop          REAL,
    target        REAL,
    spread        REAL,
    opened_at     INTEGER NOT NULL,
    hold_until    INTEGER,
    status        TEXT NOT NULL CHECK (status IN ('open', 'closed', 'none')),
    exit          REAL,
    exit_reason   TEXT,
    r             REAL,
    closed_at     INTEGER,
    checked_until INTEGER,
    confidence    REAL,
    reasoning     TEXT NOT NULL DEFAULT '',
    in_tokens     INTEGER NOT NULL DEFAULT 0,
    out_tokens    INTEGER NOT NULL DEFAULT 0,
    twin_id       TEXT
);
CREATE INDEX shadow_open ON shadow_trades(status, epic);
`,
	// 9: V2 autopilot: trade candidates, every agent decision, every execution.
	`
CREATE TABLE candidates (
    id           TEXT PRIMARY KEY,
    user_id      TEXT NOT NULL REFERENCES users(id),
    source       TEXT NOT NULL,                      -- discovery, chatgpt
    epic         TEXT NOT NULL,
    direction    TEXT NOT NULL CHECK (direction IN ('BUY', 'SELL')),
    strategy     TEXT NOT NULL DEFAULT '',
    entry_min    REAL NOT NULL,
    entry_max    REAL NOT NULL,
    stop         REAL NOT NULL,
    target       REAL NOT NULL,
    rationale    TEXT NOT NULL DEFAULT '',
    status       TEXT NOT NULL,
    reviews      INTEGER NOT NULL DEFAULT 0,
    max_reviews  INTEGER NOT NULL DEFAULT 8,
    next_at      INTEGER,                            -- next review or price check
    expires_at   INTEGER NOT NULL,
    last_reason  TEXT NOT NULL DEFAULT '',
    size         REAL,
    deal_id      TEXT,
    created_at   INTEGER NOT NULL,
    updated_at   INTEGER NOT NULL,
    version      INTEGER NOT NULL DEFAULT 1           -- optimistic concurrency
);
CREATE INDEX candidates_status ON candidates(user_id, status, next_at);

CREATE TABLE agent_decisions (
    id             TEXT PRIMARY KEY,
    user_id        TEXT NOT NULL,
    candidate_id   TEXT,
    agent          TEXT NOT NULL,                    -- discovery, confirmation, position_manager, review
    epic           TEXT NOT NULL DEFAULT '',
    provider       TEXT NOT NULL,
    model          TEXT NOT NULL,
    prompt_version TEXT NOT NULL,
    verdict        TEXT NOT NULL DEFAULT '',
    output         TEXT NOT NULL DEFAULT '{}',
    in_tokens      INTEGER NOT NULL DEFAULT 0,
    out_tokens     INTEGER NOT NULL DEFAULT 0,
    cost_usd       REAL NOT NULL DEFAULT 0,
    latency_ms     INTEGER NOT NULL DEFAULT 0,
    status         TEXT NOT NULL,                    -- ok, invalid, error, blocked
    error          TEXT NOT NULL DEFAULT '',
    created_at     INTEGER NOT NULL
);
CREATE INDEX agent_decisions_time ON agent_decisions(user_id, created_at);

CREATE TABLE executions (
    id              TEXT PRIMARY KEY,
    idempotency_key TEXT NOT NULL UNIQUE,
    user_id         TEXT NOT NULL,
    candidate_id    TEXT,
    action          TEXT NOT NULL,                   -- OPEN_POSITION, MODIFY_PROTECTION, CLOSE_POSITION
    epic            TEXT NOT NULL,
    request         TEXT NOT NULL,                   -- JSON
    status          TEXT NOT NULL,                   -- sending, done, failed, reconciling, unknown
    deal_id         TEXT,
    requested_price REAL,
    executed_price  REAL,
    slippage        REAL,
    broker_ms       INTEGER,
    error           TEXT NOT NULL DEFAULT '',
    created_at      INTEGER NOT NULL,
    updated_at      INTEGER NOT NULL
);
`,
	// 10: autopilot seasons. A round is one market looked at by every team
	// on the same snapshot; each team's answer is a proposal, which is also
	// its paper trade. The committee's pick may become the live trade.
	`
CREATE TABLE rounds (
    id            TEXT PRIMARY KEY,
    user_id       TEXT NOT NULL,
    season        INTEGER NOT NULL,
    epic          TEXT NOT NULL,
    trigger       TEXT NOT NULL,                      -- screener, scout, chatgpt
    status        TEXT NOT NULL,                      -- running, decided, failed
    snapshot      TEXT NOT NULL DEFAULT '',
    labels        TEXT NOT NULL DEFAULT '{}',         -- JSON blind label -> team
    committee     TEXT NOT NULL DEFAULT '{}',         -- JSON committee answer
    winner_team   TEXT NOT NULL DEFAULT '',
    live_status   TEXT NOT NULL DEFAULT '',           -- '', skipped, open, closed, failed
    live_note     TEXT NOT NULL DEFAULT '',
    live_deal_id  TEXT NOT NULL DEFAULT '',
    live_size     REAL NOT NULL DEFAULT 0,
    live_risk     REAL NOT NULL DEFAULT 0,            -- account currency at the stop
    live_entry    REAL NOT NULL DEFAULT 0,
    live_pnl      REAL,
    live_r        REAL,
    live_closed_at INTEGER,
    cost_usd      REAL NOT NULL DEFAULT 0,
    created_at    INTEGER NOT NULL,
    updated_at    INTEGER NOT NULL
);
CREATE INDEX rounds_time ON rounds(user_id, created_at);
CREATE INDEX rounds_live ON rounds(live_status);

CREATE TABLE proposals (
    id             TEXT PRIMARY KEY,
    round_id       TEXT NOT NULL REFERENCES rounds(id),
    user_id        TEXT NOT NULL,
    season         INTEGER NOT NULL,
    team           TEXT NOT NULL,
    label          TEXT NOT NULL DEFAULT '',
    epic           TEXT NOT NULL,
    action         TEXT NOT NULL,                     -- BUY, SELL, NONE
    entry          REAL NOT NULL DEFAULT 0,           -- simulated fill
    entry_min      REAL NOT NULL DEFAULT 0,
    entry_max      REAL NOT NULL DEFAULT 0,
    stop           REAL NOT NULL DEFAULT 0,
    target         REAL NOT NULL DEFAULT 0,
    max_hold_min   INTEGER NOT NULL DEFAULT 0,
    confidence     REAL NOT NULL DEFAULT 0,
    thesis         TEXT NOT NULL DEFAULT '',
    detail         TEXT NOT NULL DEFAULT '{}',        -- JSON: discovery, confirmation, judges
    judge_score    REAL,
    committee_score REAL,
    winner         INTEGER NOT NULL DEFAULT 0,
    valid          INTEGER NOT NULL DEFAULT 1,        -- answered with valid JSON
    cost_usd       REAL NOT NULL DEFAULT 0,
    latency_ms     INTEGER NOT NULL DEFAULT 0,
    paper_status   TEXT NOT NULL DEFAULT 'none',      -- none, open, closed
    hold_until     INTEGER,
    checked_until  INTEGER,
    exit           REAL,
    exit_reason    TEXT NOT NULL DEFAULT '',
    r              REAL,
    closed_at      INTEGER,
    created_at     INTEGER NOT NULL
);
CREATE INDEX proposals_round ON proposals(round_id);
CREATE INDEX proposals_paper ON proposals(paper_status);
CREATE INDEX proposals_team ON proposals(user_id, season, team);
`,
	// 11: position management. The original stop keeps R honest after the
	// manager moves a stop; milestones and reviews pace the manager agent.
	`
ALTER TABLE proposals ADD COLUMN init_stop REAL NOT NULL DEFAULT 0;
ALTER TABLE proposals ADD COLUMN milestone INTEGER NOT NULL DEFAULT 0;
ALTER TABLE proposals ADD COLUMN reviews INTEGER NOT NULL DEFAULT 0;
ALTER TABLE proposals ADD COLUMN last_review_at INTEGER;
`,
	// 12: evaluation data. Full inference records, proposal kinds (team ideas,
	// counterfactuals, baselines, unmanaged twins), change times for export,
	// and every Risk Engine verdict.
	`
ALTER TABLE agent_decisions ADD COLUMN team TEXT NOT NULL DEFAULT '';
ALTER TABLE agent_decisions ADD COLUMN role TEXT NOT NULL DEFAULT '';
ALTER TABLE agent_decisions ADD COLUMN effort TEXT NOT NULL DEFAULT '';
ALTER TABLE agent_decisions ADD COLUMN cached_tokens INTEGER NOT NULL DEFAULT 0;
ALTER TABLE agent_decisions ADD COLUMN reasoning_tokens INTEGER NOT NULL DEFAULT 0;
ALTER TABLE agent_decisions ADD COLUMN schema_status TEXT NOT NULL DEFAULT '';
ALTER TABLE proposals ADD COLUMN kind TEXT NOT NULL DEFAULT 'team';
ALTER TABLE proposals ADD COLUMN updated_at INTEGER NOT NULL DEFAULT 0;
CREATE INDEX proposals_updated ON proposals(updated_at);
CREATE INDEX rounds_updated ON rounds(updated_at);
CREATE INDEX executions_updated ON executions(updated_at);

CREATE TABLE risk_checks (
    id           TEXT PRIMARY KEY,
    user_id      TEXT NOT NULL,
    round_id     TEXT NOT NULL DEFAULT '',
    proposal_id  TEXT NOT NULL DEFAULT '',
    epic         TEXT NOT NULL,
    direction    TEXT NOT NULL,
    allowed      INTEGER NOT NULL,
    verdict      TEXT NOT NULL,                     -- JSON Verdict
    overrides    TEXT NOT NULL DEFAULT '[]',
    latency_us   INTEGER NOT NULL DEFAULT 0,
    created_at   INTEGER NOT NULL
);
CREATE INDEX risk_checks_time ON risk_checks(created_at);
`,
	// 13: performance reviews (weekly AI review of results and recommendations).
	`
CREATE TABLE reviews (
    id           TEXT PRIMARY KEY,
    user_id      TEXT NOT NULL,
    season       INTEGER NOT NULL,
    period_start INTEGER NOT NULL,
    period_end   INTEGER NOT NULL,
    provider     TEXT NOT NULL,
    model        TEXT NOT NULL,
    output       TEXT NOT NULL,                     -- JSON
    cost_usd     REAL NOT NULL DEFAULT 0,
    created_at   INTEGER NOT NULL
);
`,
	// 14: model evaluations (rubric metrics per decision, by an evaluator
	// model from a different provider than the one evaluated).
	`
CREATE TABLE evaluations (
    id           TEXT PRIMARY KEY,
    user_id      TEXT NOT NULL,
    round_id     TEXT NOT NULL,
    proposal_id  TEXT NOT NULL,
    team         TEXT NOT NULL,
    role         TEXT NOT NULL,
    model        TEXT NOT NULL DEFAULT '',          -- the evaluated model
    evaluator    TEXT NOT NULL,                     -- provider/model that graded
    scores       TEXT NOT NULL,                     -- JSON metric -> score (1-5)
    explanation  TEXT NOT NULL DEFAULT '',
    cost_usd     REAL NOT NULL DEFAULT 0,
    created_at   INTEGER NOT NULL
);
CREATE INDEX evaluations_round ON evaluations(round_id);
`,
	// 15: AI security. Every Model Armor verdict, and the screening latency,
	// cost and verdict on each model call.
	`
CREATE TABLE security_events (
    id           TEXT PRIMARY KEY,
    trace_id     TEXT NOT NULL DEFAULT '',
    agent        TEXT NOT NULL DEFAULT '',
    provider     TEXT NOT NULL,
    model        TEXT NOT NULL,
    direction    TEXT NOT NULL,                     -- input, output
    verdict      TEXT NOT NULL,                     -- PASS, MATCH, ERROR
    filters      TEXT NOT NULL DEFAULT '[]',        -- JSON
    template     TEXT NOT NULL DEFAULT '',
    mode         TEXT NOT NULL DEFAULT '',
    blocked      INTEGER NOT NULL DEFAULT 0,
    latency_ms   INTEGER NOT NULL DEFAULT 0,
    chars        INTEGER NOT NULL DEFAULT 0,
    est_cost_usd REAL NOT NULL DEFAULT 0,
    error        TEXT NOT NULL DEFAULT '',
    created_at   INTEGER NOT NULL
);
CREATE INDEX security_events_time ON security_events(created_at);
ALTER TABLE agent_decisions ADD COLUMN armor_in_ms INTEGER NOT NULL DEFAULT 0;
ALTER TABLE agent_decisions ADD COLUMN armor_out_ms INTEGER NOT NULL DEFAULT 0;
ALTER TABLE agent_decisions ADD COLUMN armor_cost_usd REAL NOT NULL DEFAULT 0;
ALTER TABLE agent_decisions ADD COLUMN security_verdict TEXT NOT NULL DEFAULT '';
`,
	// 16: candidate pipeline. Candidates link to the round and proposal they
	// came from; history keeps every state change and review.
	`
ALTER TABLE candidates ADD COLUMN round_id TEXT NOT NULL DEFAULT '';
ALTER TABLE candidates ADD COLUMN proposal_id TEXT NOT NULL DEFAULT '';
ALTER TABLE candidates ADD COLUMN team TEXT NOT NULL DEFAULT '';
ALTER TABLE candidates ADD COLUMN max_hold_min INTEGER NOT NULL DEFAULT 0;
ALTER TABLE candidates ADD COLUMN history TEXT NOT NULL DEFAULT '[]';
CREATE INDEX candidates_updated ON candidates(updated_at);
`,
	// 17: gateway reliability on each model call.
	`
ALTER TABLE agent_decisions ADD COLUMN retries INTEGER NOT NULL DEFAULT 0;
ALTER TABLE agent_decisions ADD COLUMN fallback_used INTEGER NOT NULL DEFAULT 0;
ALTER TABLE agent_decisions ADD COLUMN primary_model TEXT NOT NULL DEFAULT '';
`,
	// 18: the Cloud Trace id of each round (links the database to traces).
	`
ALTER TABLE rounds ADD COLUMN trace_id TEXT NOT NULL DEFAULT '';
`,
	// 19: position-management triggers. The original target keeps milestones
	// honest after a take-profit change; the peak progress detects giveback;
	// triggers lists the one-time triggers already reviewed.
	`
ALTER TABLE proposals ADD COLUMN init_target REAL NOT NULL DEFAULT 0;
ALTER TABLE proposals ADD COLUMN peak_progress REAL NOT NULL DEFAULT 0;
ALTER TABLE proposals ADD COLUMN triggers TEXT NOT NULL DEFAULT '';
`,
	// 20: transactional outbox for domain events (published to Pub/Sub) and
	// the record of events a consumer already handled (idempotency).
	`
CREATE TABLE outbox (
    id           TEXT PRIMARY KEY,
    type         TEXT NOT NULL,
    aggregate_id TEXT NOT NULL DEFAULT '',
    user_id      TEXT NOT NULL DEFAULT '',
    payload      TEXT NOT NULL,                     -- JSON
    created_at   INTEGER NOT NULL,
    published_at INTEGER,
    attempts     INTEGER NOT NULL DEFAULT 0,
    last_error   TEXT NOT NULL DEFAULT ''
);
CREATE INDEX outbox_pending ON outbox(published_at, created_at);

CREATE TABLE processed_events (
    event_id     TEXT PRIMARY KEY,
    consumer     TEXT NOT NULL,
    processed_at INTEGER NOT NULL
);
`,
	// 21: the owner's own trades (human channel), reconciled from the broker
	// and kept apart from the autopilot's records.
	`
CREATE TABLE human_trades (
    id               TEXT PRIMARY KEY,
    user_id          TEXT NOT NULL,
    deal_id          TEXT NOT NULL,
    epic             TEXT NOT NULL,
    direction        TEXT NOT NULL,
    size             REAL NOT NULL DEFAULT 0,        -- executed
    requested_size   REAL NOT NULL DEFAULT 0,        -- what the owner asked for (0: unknown)
    recommended_size REAL NOT NULL DEFAULT 0,        -- what the AI suggested (0: none)
    entry            REAL NOT NULL DEFAULT 0,
    stop             REAL NOT NULL DEFAULT 0,        -- at entry (0: none)
    target           REAL NOT NULL DEFAULT 0,        -- at entry (0: none)
    exit             REAL NOT NULL DEFAULT 0,
    pnl              REAL,                           -- realized, account currency
    costs            REAL NOT NULL DEFAULT 0,        -- funding and other charges
    currency         TEXT NOT NULL DEFAULT '',
    r                REAL,                           -- realized R against the stop at entry (null: no stop)
    status           TEXT NOT NULL DEFAULT 'open',   -- open, closed
    channel          TEXT NOT NULL DEFAULT 'HUMAN_UNCLASSIFIED',
    origin           TEXT NOT NULL DEFAULT 'broker', -- broker (opened on Capital.com), tradingfloor (place_trade)
    proposal_id      TEXT NOT NULL DEFAULT '',
    round_id         TEXT NOT NULL DEFAULT '',
    management       TEXT NOT NULL DEFAULT 'manual', -- manual, ai_recommend, ai_autonomous
    compliance       TEXT NOT NULL DEFAULT '{}',     -- JSON: violations, approved exceptions
    rationale        TEXT NOT NULL DEFAULT '',
    snapshot         TEXT NOT NULL DEFAULT '',
    events           TEXT NOT NULL DEFAULT '[]',     -- JSON: every open, change and close, with who did it
    notes            TEXT NOT NULL DEFAULT '[]',     -- JSON: the owner's annotations
    opened_at        INTEGER NOT NULL,
    closed_at        INTEGER,
    created_at       INTEGER NOT NULL,
    updated_at       INTEGER NOT NULL,
    UNIQUE (user_id, deal_id)
);
CREATE INDEX human_trades_user ON human_trades(user_id, opened_at);
`,
	// entry orders: a ChatGPT setup's trigger (JSON; '' = price in range).
	`
ALTER TABLE candidates ADD COLUMN entry_trigger TEXT NOT NULL DEFAULT '';
`,
	// The owner's request of 2026-12-31: remove two oil trades spoiled by the
	// owner's own actions, so they don't count in the rule's results: the
	// rule's live sell of 2026-12-30 (its stop moved by hand) and a trade the
	// owner opened on Capital.com. The sync skips both deals (removedDeals).
	`
DELETE FROM proposals WHERE round_id = 'rnd_lohtgzzy7t5oz23i';
DELETE FROM candidates WHERE round_id = 'rnd_lohtgzzy7t5oz23i' OR deal_id = '00000000-843a-01af-0426-8d810000d60e';
DELETE FROM risk_checks WHERE round_id = 'rnd_lohtgzzy7t5oz23i';
DELETE FROM evaluations WHERE round_id = 'rnd_lohtgzzy7t5oz23i';
DELETE FROM executions WHERE deal_id IN ('00000000-843a-01af-0426-8d810000d60e', '00000000-8440-eb92-0426-8d810000d60e');
DELETE FROM trades WHERE deal_id IN ('00000000-843a-01af-0426-8d810000d60e', '00000000-8440-eb92-0426-8d810000d60e');
DELETE FROM alerts WHERE deal_id IN ('00000000-843a-01af-0426-8d810000d60e', '00000000-8440-eb92-0426-8d810000d60e');
DELETE FROM human_trades WHERE id = 'ht_cn2eepkkiccbf7z6' OR deal_id IN ('00000000-843a-01af-0426-8d810000d60e', '00000000-8440-eb92-0426-8d810000d60e');
DELETE FROM rounds WHERE id = 'rnd_lohtgzzy7t5oz23i';
`,
}
