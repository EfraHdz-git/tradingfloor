-- TradingBud analytics views (dataset `tradingbud`). Tables are appended as
-- versions by the server's exporter; these views keep the latest version of
-- each id and answer the evaluation questions. Apply with
-- deploy/bigquery/apply.py (idempotent: CREATE OR REPLACE).

-- Latest version of each row.
CREATE OR REPLACE VIEW `tradingbud.v_rounds` AS
SELECT * EXCEPT(rn) FROM (
  SELECT *, ROW_NUMBER() OVER (PARTITION BY id ORDER BY updated_at DESC) AS rn FROM `tradingbud.rounds`)
WHERE rn = 1;

CREATE OR REPLACE VIEW `tradingbud.v_proposals` AS
SELECT * EXCEPT(rn) FROM (
  SELECT *, ROW_NUMBER() OVER (PARTITION BY id ORDER BY updated_at DESC) AS rn FROM `tradingbud.proposals`)
WHERE rn = 1;

CREATE OR REPLACE VIEW `tradingbud.v_executions` AS
SELECT * EXCEPT(rn) FROM (
  SELECT *, ROW_NUMBER() OVER (PARTITION BY id ORDER BY updated_at DESC) AS rn FROM `tradingbud.executions`)
WHERE rn = 1;

CREATE OR REPLACE VIEW `tradingbud.v_model_calls` AS
SELECT * EXCEPT(rn) FROM (
  SELECT *, ROW_NUMBER() OVER (PARTITION BY id ORDER BY created_at DESC) AS rn FROM `tradingbud.agent_decisions`)
WHERE rn = 1;

-- Per role x model x effort: reliability, cost and latency of every call.
CREATE OR REPLACE VIEW `tradingbud.v_model_leaderboard` AS
SELECT role, team, provider, model, effort, prompt_version,
  COUNT(*) AS calls,
  ROUND(100 * COUNTIF(schema_status = 'PASS') / COUNT(*), 1) AS schema_ok_pct,
  ROUND(100 * COUNTIF(status != 'ok') / COUNT(*), 1) AS error_pct,
  ROUND(SUM(cost_usd), 4) AS cost_usd,
  ROUND(AVG(cost_usd), 5) AS cost_per_call_usd,
  APPROX_QUANTILES(latency_ms, 100)[OFFSET(50)] AS latency_p50_ms,
  APPROX_QUANTILES(latency_ms, 100)[OFFSET(95)] AS latency_p95_ms,
  APPROX_QUANTILES(latency_ms, 100)[OFFSET(99)] AS latency_p99_ms,
  ROUND(AVG(in_tokens)) AS avg_in_tokens,
  ROUND(AVG(out_tokens)) AS avg_out_tokens,
  ROUND(AVG(reasoning_tokens)) AS avg_reasoning_tokens,
  ROUND(SAFE_DIVIDE(SUM(cached_tokens), SUM(in_tokens)) * 100, 1) AS cached_input_pct
FROM `tradingbud.v_model_calls`
WHERE role NOT IN ('', 'check')
GROUP BY role, team, provider, model, effort, prompt_version;

-- Paper results per contender (teams and non-AI baselines), after costs, in R.
CREATE OR REPLACE VIEW `tradingbud.v_contender_results` AS
SELECT season, kind, team,
  COUNTIF(action != 'NONE') AS ideas,
  COUNTIF(paper_status IN ('open', 'closed')) AS trades,
  COUNTIF(paper_status = 'missed') AS missed_entries,
  COUNTIF(paper_status = 'closed') AS closed,
  ROUND(SUM(IF(paper_status = 'closed', r, 0)), 3) AS total_r,
  ROUND(AVG(IF(paper_status = 'closed', r, NULL)), 3) AS avg_r,
  ROUND(100 * SAFE_DIVIDE(COUNTIF(paper_status = 'closed' AND r > 0), COUNTIF(paper_status = 'closed')), 1) AS win_pct,
  ROUND(SAFE_DIVIDE(SUM(IF(r > 0, r, 0)), -SUM(IF(r < 0, r, 0))), 2) AS profit_factor,
  COUNTIF(winner = 1) AS rounds_won,
  ROUND(AVG(judge_score), 2) AS avg_judge_score
FROM `tradingbud.v_proposals`
WHERE kind IN ('team', 'rule', 'random')
GROUP BY season, kind, team;

-- Was confirmation right? Final decision vs the discovery agent's own idea.
CREATE OR REPLACE VIEW `tradingbud.v_confirmation_value` AS
SELECT t.season, t.team, JSON_VALUE(d.detail, '$.why') AS verdict,
  COUNT(*) AS cases,
  ROUND(SUM(IF(t.paper_status = 'closed', t.r, 0) - d.r), 3) AS value_added_r,
  ROUND(100 * SAFE_DIVIDE(COUNTIF(JSON_VALUE(d.detail, '$.why') = 'rejected' AND d.r < 0),
    COUNTIF(JSON_VALUE(d.detail, '$.why') = 'rejected')), 1) AS correct_reject_pct
FROM `tradingbud.v_proposals` d
JOIN `tradingbud.v_proposals` t ON t.round_id = d.round_id AND t.team = d.team AND t.kind = 'team'
WHERE d.kind = 'discovery' AND d.paper_status = 'closed' AND t.paper_status IN ('closed', 'none', 'missed')
GROUP BY t.season, t.team, verdict;

-- Does the Position Manager add value? Managed trade vs its unmanaged twin.
CREATE OR REPLACE VIEW `tradingbud.v_manager_value` AS
SELECT t.season, t.team,
  COUNT(*) AS pairs,
  ROUND(SUM(t.r - u.r), 3) AS value_added_r,
  ROUND(AVG(t.r - u.r), 3) AS avg_value_r,
  SUM(t.reviews) AS reviews
FROM `tradingbud.v_proposals` t
JOIN `tradingbud.v_proposals` u ON u.round_id = t.round_id AND u.team = t.team AND u.kind = 'unmanaged'
WHERE t.kind = 'team' AND t.paper_status = 'closed' AND u.paper_status = 'closed'
GROUP BY t.season, t.team;

-- Does stated confidence predict results?
CREATE OR REPLACE VIEW `tradingbud.v_confidence_calibration` AS
SELECT team, CAST(FLOOR(confidence * 5) / 5 AS STRING) AS confidence_bucket,
  COUNT(*) AS closed, ROUND(AVG(r), 3) AS avg_r,
  ROUND(100 * COUNTIF(r > 0) / COUNT(*), 1) AS win_pct
FROM `tradingbud.v_proposals`
WHERE kind = 'team' AND paper_status = 'closed'
GROUP BY team, confidence_bucket;

-- Do judges' grades and the committee's scores predict results?
CREATE OR REPLACE VIEW `tradingbud.v_grade_vs_outcome` AS
SELECT team, COUNT(*) AS closed,
  ROUND(CORR(judge_score, r), 3) AS judge_score_corr,
  ROUND(CORR(committee_score, r), 3) AS committee_score_corr,
  ROUND(CORR(confidence, r), 3) AS confidence_corr
FROM `tradingbud.v_proposals`
WHERE kind = 'team' AND paper_status = 'closed'
GROUP BY team;

-- The committee vs a random pick and vs following any single team, per round.
CREATE OR REPLACE VIEW `tradingbud.v_committee_vs_alternatives` AS
WITH settled AS (
  SELECT round_id,
    LOGICAL_AND(paper_status IN ('closed', 'missed', 'none')) AS done,
    SUM(IF(winner = 1 AND paper_status = 'closed', r, 0)) AS committee_r,
    SUM(IF(paper_status = 'closed', r, 0)) / (COUNTIF(action != 'NONE' AND paper_status != 'missed') + 1) AS random_pick_r
  FROM `tradingbud.v_proposals` WHERE kind = 'team' GROUP BY round_id)
SELECT COUNT(*) AS settled_rounds, ROUND(SUM(committee_r), 3) AS committee_r, ROUND(SUM(random_pick_r), 3) AS random_pick_r
FROM settled WHERE done;

-- Grounding: share of price claims not found in the snapshot, per team.
CREATE OR REPLACE VIEW `tradingbud.v_grounding` AS
SELECT team,
  SUM(CAST(JSON_VALUE(detail, '$.grounding.price_claims') AS INT64)) AS price_claims,
  SUM(CAST(JSON_VALUE(detail, '$.grounding.unverified') AS INT64)) AS unverified,
  ROUND(100 * SAFE_DIVIDE(SUM(CAST(JSON_VALUE(detail, '$.grounding.unverified') AS INT64)),
    SUM(CAST(JSON_VALUE(detail, '$.grounding.price_claims') AS INT64))), 1) AS unverified_pct
FROM `tradingbud.v_proposals`
WHERE kind = 'team'
GROUP BY team;

-- Results by market and Mexico City hour of entry.
CREATE OR REPLACE VIEW `tradingbud.v_results_by_market_hour` AS
SELECT team, epic, EXTRACT(HOUR FROM created_at AT TIME ZONE 'America/Mexico_City') AS hour_mx,
  COUNT(*) AS closed, ROUND(SUM(r), 3) AS total_r, ROUND(AVG(r), 3) AS avg_r
FROM `tradingbud.v_proposals`
WHERE kind IN ('team', 'rule', 'random') AND paper_status = 'closed'
GROUP BY team, epic, hour_mx;

-- Does more reasoning effort pay? Model calls joined to the proposals they produced.
CREATE OR REPLACE VIEW `tradingbud.v_effort_value` AS
SELECT c.role, c.provider, c.model, c.effort,
  COUNT(DISTINCT p.id) AS settled_proposals,
  ROUND(AVG(p.r), 3) AS avg_r,
  ROUND(SUM(c.cost_usd), 4) AS cost_usd,
  ROUND(SAFE_DIVIDE(SUM(c.cost_usd), COUNT(DISTINCT p.id)), 4) AS cost_per_settled_proposal
FROM `tradingbud.v_model_calls` c
JOIN `tradingbud.v_proposals` p ON p.round_id = c.candidate_id AND p.team = c.team AND p.kind = 'team'
WHERE c.role IN ('discovery', 'confirmation') AND p.paper_status = 'closed'
GROUP BY c.role, c.provider, c.model, c.effort;

-- AI spend per day, provider and role.
CREATE OR REPLACE VIEW `tradingbud.v_ai_cost_daily` AS
SELECT DATE(created_at, 'America/Mexico_City') AS day, provider, role, model,
  COUNT(*) AS calls, ROUND(SUM(cost_usd), 4) AS cost_usd
FROM `tradingbud.v_model_calls`
GROUP BY day, provider, role, model;

-- Live vs paper for the same decision: execution cost and slippage.
CREATE OR REPLACE VIEW `tradingbud.v_execution_quality` AS
SELECT r.winner_team AS team, r.epic, COUNT(*) AS live_trades,
  ROUND(AVG(r.live_r - p.r), 3) AS avg_live_minus_paper_r,
  ROUND(AVG(e.slippage), 6) AS avg_slippage,
  APPROX_QUANTILES(e.broker_ms, 100)[OFFSET(95)] AS broker_p95_ms
FROM `tradingbud.v_rounds` r
JOIN `tradingbud.v_proposals` p ON p.round_id = r.id AND p.winner = 1 AND p.kind = 'team'
LEFT JOIN `tradingbud.v_executions` e ON e.idempotency_key = CONCAT('round:', r.id)
WHERE r.live_status = 'closed' AND p.paper_status = 'closed'
GROUP BY team, r.epic;

-- Rubric scores (1-5) per team and evaluator: cross-provider evaluators grade
-- the five metrics; Vertex's managed evaluation grades decision_quality.
CREATE OR REPLACE VIEW `tradingbud.v_evaluations` AS
SELECT team, evaluator, COUNT(*) AS decisions,
  ROUND(AVG(CAST(JSON_VALUE(scores, '$.groundedness') AS FLOAT64)), 2) AS groundedness,
  ROUND(AVG(CAST(JSON_VALUE(scores, '$.instruction_following') AS FLOAT64)), 2) AS instruction_following,
  ROUND(AVG(CAST(JSON_VALUE(scores, '$.decision_correctness') AS FLOAT64)), 2) AS decision_correctness,
  ROUND(AVG(CAST(JSON_VALUE(scores, '$.risk_compliance') AS FLOAT64)), 2) AS risk_compliance,
  ROUND(AVG(CAST(JSON_VALUE(scores, '$.no_hallucination') AS FLOAT64)), 2) AS no_hallucination,
  ROUND(AVG(CAST(JSON_VALUE(scores, '$.decision_quality') AS FLOAT64)), 2) AS decision_quality,
  ROUND(SUM(cost_usd), 4) AS cost_usd
FROM `tradingbud.evaluations`
GROUP BY team, evaluator;

-- Do evaluator scores predict paper results?
CREATE OR REPLACE VIEW `tradingbud.v_evaluation_vs_outcome` AS
SELECT e.team, COUNT(*) AS closed,
  ROUND(CORR(CAST(JSON_VALUE(e.scores, '$.decision_correctness') AS FLOAT64), p.r), 3) AS decision_correctness_corr,
  ROUND(CORR(CAST(JSON_VALUE(e.scores, '$.groundedness') AS FLOAT64), p.r), 3) AS groundedness_corr,
  ROUND(CORR(CAST(JSON_VALUE(e.scores, '$.decision_quality') AS FLOAT64), p.r), 3) AS managed_quality_corr
FROM `tradingbud.evaluations` e
JOIN `tradingbud.v_proposals` p ON p.id = e.proposal_id
WHERE p.paper_status = 'closed'
GROUP BY e.team;

-- Every provider's committee on the same rounds: what it picked and what that pick did.
CREATE OR REPLACE VIEW `tradingbud.v_committee_panel` AS
WITH picks AS (
  SELECT r.id AS round_id, r.epic, r.created_at,
    JSON_VALUE(p, '$.route.provider') AS provider, JSON_VALUE(p, '$.route.model') AS model,
    JSON_VALUE(p, '$.winner') AS label, CAST(JSON_VALUE(p, '$.decides') AS BOOL) AS decides
  FROM `tradingbud.v_rounds` r, UNNEST(JSON_QUERY_ARRAY(r.committee, '$.panel')) p
  WHERE JSON_VALUE(p, '$.error') IS NULL)
SELECT k.provider, k.model, COUNT(*) AS rounds, COUNTIF(k.decides) AS decided,
  COUNTIF(pr.action = 'NONE' OR k.label = 'NONE') AS no_trade_picks,
  ROUND(SUM(IF(pr.paper_status = 'closed', pr.r, 0)), 3) AS picks_r
FROM picks k
LEFT JOIN `tradingbud.v_proposals` pr ON pr.round_id = k.round_id AND pr.label = k.label AND pr.kind = 'team'
GROUP BY k.provider, k.model;

-- Skill and selectivity per team: its own trades vs the forced setups it gave
-- on the rounds it said NONE (paper only, never judged or traded live).
-- selectivity_r > 0: the team stays out of the worse trades.
CREATE OR REPLACE VIEW `tradingbud.v_forced_setups` AS
WITH t AS (
  SELECT team, kind, COUNT(*) AS closed, AVG(r) AS avg_r, SUM(r) AS total_r
  FROM `tradingbud.v_proposals`
  WHERE kind IN ('team', 'forced') AND paper_status = 'closed' AND r IS NOT NULL
  GROUP BY team, kind)
SELECT team,
  MAX(IF(kind = 'team', closed, NULL)) AS trades_closed,
  ROUND(MAX(IF(kind = 'team', avg_r, NULL)), 3) AS trades_avg_r,
  MAX(IF(kind = 'forced', closed, NULL)) AS forced_closed,
  ROUND(MAX(IF(kind = 'forced', avg_r, NULL)), 3) AS forced_avg_r,
  ROUND(MAX(IF(kind = 'forced', total_r, NULL)), 3) AS forced_total_r,
  ROUND(MAX(IF(kind = 'team', avg_r, NULL)) - MAX(IF(kind = 'forced', avg_r, NULL)), 3) AS selectivity_r
FROM t
GROUP BY team;

-- Google Cloud's bill (Billing Export, standard usage cost) per day and
-- service, in USD: gross cost, credits applied, and what was actually charged.
CREATE OR REPLACE VIEW `tradingbud.v_cloud_cost_daily` AS
SELECT DATE(usage_start_time, 'America/Mexico_City') AS day, service.description AS service,
  ROUND(SUM(cost / currency_conversion_rate), 4) AS gross_usd,
  ROUND(SUM((SELECT IFNULL(SUM(c.amount), 0) FROM UNNEST(credits) c) / currency_conversion_rate), 4) AS credits_usd,
  ROUND(SUM((cost + (SELECT IFNULL(SUM(c.amount), 0) FROM UNNEST(credits) c)) / currency_conversion_rate), 4) AS charged_usd,
  ANY_VALUE(currency) AS bill_currency
FROM `tradingbud.gcp_billing_export_v1_010E74_4571E2_510960`
WHERE project.id = 'codetrend-personal-tradelab'
GROUP BY day, service;

-- Reconciliation: what the gateway recorded for Google model calls vs what
-- Google billed for Vertex AI. Vertex also bills managed evaluation, which the
-- gateway doesn't price, so billed above recorded by a little is expected; a
-- large gap means a price in internal/ai is wrong.
CREATE OR REPLACE VIEW `tradingbud.v_ai_cost_reconciliation` AS
WITH billed AS (
  SELECT day, SUM(gross_usd) AS billed_usd, SUM(charged_usd) AS charged_usd
  FROM `tradingbud.v_cloud_cost_daily`
  WHERE service = 'Vertex AI'
  GROUP BY day),
recorded AS (
  SELECT day, SUM(cost_usd) AS recorded_usd, SUM(calls) AS calls
  FROM `tradingbud.v_ai_cost_daily`
  WHERE provider = 'google'
  GROUP BY day)
SELECT COALESCE(b.day, r.day) AS day, r.calls,
  ROUND(r.recorded_usd, 4) AS recorded_usd,
  ROUND(b.billed_usd, 4) AS billed_usd,
  ROUND(b.charged_usd, 4) AS charged_after_credits_usd,
  ROUND(b.billed_usd - r.recorded_usd, 4) AS gap_usd,
  ROUND(SAFE_DIVIDE(b.billed_usd - r.recorded_usd, r.recorded_usd) * 100, 1) AS gap_pct
FROM billed b FULL JOIN recorded r ON b.day = r.day;
