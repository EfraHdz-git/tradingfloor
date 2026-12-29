package auto

import (
	"regexp"

	"github.com/EfraHdz-git/tradingbud/internal/ai"
)

// Team is one competitor: a provider with a model for each role.
type Team struct {
	Name         string   `json:"name"`
	Discovery    ai.Route `json:"discovery"`
	Confirmation ai.Route `json:"confirmation"`
	Judge        ai.Route `json:"judge"`   // grades the other teams' proposals, blind
	Manager      ai.Route `json:"manager"` // decides stop moves and exits on the team's open positions
}

// Lineup is the season's configuration (stored in settings, editable).
type Lineup struct {
	Teams     []Team   `json:"teams"`
	Committee ai.Route `json:"committee"` // superseded by Committees
	// Committees: one per provider, all decide every round; which one's
	// decision counts rotates, the others are shadow committees.
	Committees []ai.Route `json:"committees"`
	// ChatGPTConfirmers confirm ChatGPT's setups (never OpenAI, ChatGPT's own
	// provider), rotating; Regimes rotate the 4-hourly regime view.
	ChatGPTConfirmers []ai.Route `json:"chatgpt_confirmers"`
	Regimes           []ai.Route `json:"regimes"`
	Scout             ai.Route   `json:"scout"`
	Reviewer          ai.Route   `json:"reviewer"` // Performance Review Agent
	// ChatGPT confirms ChatGPT's own submissions (a different provider than
	// ChatGPT's, so it isn't graded by itself).
	ChatGPT ai.Route `json:"chatgpt_confirmation"`
	Regime  ai.Route `json:"regime"` // 4-hourly market regime and bias
	// Evaluators grade decisions (a different provider than the team's).
	Evaluators map[string]ai.Route `json:"evaluators"`
	// Budgets are USD per calendar month per provider (0 = no cap);
	// DailyBudgets per day. Running out suspends discovery and evaluation,
	// never position management.
	Budgets      map[string]float64 `json:"budgets"`
	DailyBudgets map[string]float64 `json:"daily_budgets"`
	// RoleBudgets cap a role per day across providers; the support roles are
	// capped so they can't use up a provider's budget before the decisions.
	RoleBudgets map[string]float64 `json:"role_budgets"`
	// Retired are teams from earlier seasons that are no longer in the
	// lineup: they run no rounds, but their managers keep managing the open
	// trades they left.
	Retired []Team `json:"retired_teams,omitempty"`
	// Structure is how rounds work. 0/1: discovery may say NONE, judges and
	// committees pick the live trade. 2 (season 2, the owner's decision of
	// 2026-12-28): discovery always proposes its best setup and saying no is
	// the confirmer's job; the champion's confirmed idea goes live (no judges
	// or committees); managers act on triggers only; decision roles keep a
	// budget reserve; the rule study, evaluators and paper re-checks stop;
	// ChatGPT trades directly, outside rounds.
	// 3 (rule only, the owner's decision of 2026-12-29): no AI teams; the
	// screener rule's idea is each round's pick and trades live at the
	// owner's sizes; the shadow manager manages a paper copy of each rule
	// trade (never the live one) so its calls are measured against the
	// untouched trade; ChatGPT and the owner's manual trades go on as before.
	Structure int `json:"structure,omitempty"`
	// ShadowManager manages the paper copies in rule-only mode.
	ShadowManager ai.Route `json:"shadow_manager,omitempty"`
}

// V2 says whether the season-2 structure is on (also in rule-only mode).
func (l Lineup) V2() bool { return l.Structure >= 2 }

// RuleOnly says whether only the screener rule trades (structure 3).
func (l Lineup) RuleOnly() bool { return l.Structure >= 3 }

// ShadowTeam is the name the shadow manager manages its copies under.
const ShadowTeam = "shadow"

func DefaultLineup() Lineup {
	r := func(p, m, e string) ai.Route { return ai.Route{Provider: p, Model: m, Effort: e} }
	// fb: the same route with a fallback inside the same provider, so a
	// provider hiccup doesn't change which team made the decision.
	fb := func(primary, fallback ai.Route) ai.Route {
		primary.Fallback = &ai.Fallback{Provider: fallback.Provider, Model: fallback.Model, Effort: fallback.Effort}
		return primary
	}
	return Lineup{
		Teams: []Team{
			{Name: "gemini", Discovery: r("google", "gemini-3.5-flash", ai.EffortLow),
				Confirmation: r("google", "gemini-3.5-flash", ai.EffortHigh), Judge: r("google", "gemini-3.5-flash", ai.EffortLow),
				Manager: r("google", "gemini-3.5-flash", ai.EffortLow)},
			{Name: "openai", Discovery: r("openai", "gpt-6.2-sol", ai.EffortLow),
				Confirmation: fb(r("openai", "gpt-6.3-astra", ai.EffortMedium), r("openai", "gpt-6.2-sol", ai.EffortMedium)),
				Judge:        r("openai", "gpt-6-luna", ai.EffortLow),
				Manager:      r("openai", "gpt-6.2-sol", ai.EffortLow)},
			{Name: "anthropic", Discovery: fb(r("anthropic", "claude-opus-5-5", ai.EffortLow), r("anthropic", "claude-sonnet-5-5", ai.EffortLow)),
				Confirmation: fb(r("anthropic", "claude-opus-5-5", ai.EffortMedium), r("anthropic", "claude-sonnet-5-5", ai.EffortMedium)),
				Judge:        r("anthropic", "claude-haiku-5-5", ai.EffortLow),
				Manager:      r("anthropic", "claude-opus-5-5", ai.EffortLow)},
		},
		Committee: r("google", "gemini-3.5-flash", ai.EffortHigh),
		Scout:     r("anthropic", "claude-haiku-5-5", ai.EffortLow),
		Reviewer:  r("anthropic", "claude-opus-5-5", ai.EffortHigh),
		ChatGPT:   r("google", "gemini-3.5-flash", ai.EffortHigh),
		Regime:    r("google", "gemini-3.5-flash", ai.EffortMedium),
		Committees: []ai.Route{r("google", "gemini-3.5-flash", ai.EffortHigh), r("anthropic", "claude-sonnet-5-5", ai.EffortMedium),
			r("openai", "gpt-6.2-sol", ai.EffortMedium)},
		ChatGPTConfirmers: []ai.Route{r("google", "gemini-3.5-flash", ai.EffortHigh), r("anthropic", "claude-sonnet-5-5", ai.EffortMedium)},
		Regimes: []ai.Route{r("google", "gemini-3.5-flash", ai.EffortMedium), r("anthropic", "claude-sonnet-5-5", ai.EffortLow),
			r("openai", "gpt-6.2-sol", ai.EffortLow)},
		Evaluators: map[string]ai.Route{"google": r("google", "gemini-3.5-flash", ai.EffortLow),
			"openai": r("openai", "gpt-6-luna", ai.EffortLow), "anthropic": r("anthropic", "claude-haiku-5-5", ai.EffortLow)},
		// Google carries the most roles and is paid from the Cloud credit.
		// Google carries the most roles and is paid from the Cloud credit;
		// Anthropic has a monthly API credit.
		Budgets:      map[string]float64{"google": 70, "openai": 20, "anthropic": 60},
		DailyBudgets: map[string]float64{"google": 3.5, "openai": 1, "anthropic": 3},
		RoleBudgets: map[string]float64{"evaluator": 0.6, "judge": 0.5, "committee": 1.5, "regime": 0.3, "scout": 0.2,
			"reviewer": 0.5},
	}
}

// PromptVersion is recorded with every decision so results stay comparable.
const PromptVersion = "v2.10"

func strict(props map[string]any) map[string]any {
	req := make([]string, 0, len(props))
	for k := range props {
		req = append(req, k)
	}
	return map[string]any{"type": "object", "properties": props, "required": req, "additionalProperties": false}
}

var (
	numS = map[string]any{"type": "number"}
	intS = map[string]any{"type": "integer"}
	strS = map[string]any{"type": "string"}
)

func enumS(vs ...string) map[string]any { return map[string]any{"type": "string", "enum": vs} }

var discoverySchema = strict(map[string]any{
	"action":           enumS("BUY", "SELL", "NONE"),
	"entry_min":        numS,
	"entry_max":        numS,
	"stop":             numS,
	"target":           numS,
	"max_hold_minutes": intS,
	"confidence":       numS,
	"thesis":           strS,
	"invalidation":     strS,
	"evidence":         map[string]any{"type": "array", "items": strS},
	"forced_setup": strict(map[string]any{
		"action":           enumS("BUY", "SELL"),
		"entry_min":        numS,
		"entry_max":        numS,
		"stop":             numS,
		"target":           numS,
		"max_hold_minutes": intS,
		"thesis":           strS,
	}),
})

var confirmationSchema = strict(map[string]any{
	"verdict":             enumS("CONFIRM", "ADJUST", "WAIT", "REJECT"),
	"retry_after_minutes": intS,
	"entry_min":           numS,
	"entry_max":           numS,
	"stop":                numS,
	"target":              numS,
	"max_hold_minutes":    intS,
	"confidence":          numS,
	"reason":              strS,
})

var judgeSchema = strict(map[string]any{
	"scores": map[string]any{"type": "array", "items": strict(map[string]any{
		"label":           strS,
		"groundedness":    intS,
		"logic":           intS,
		"risk_discipline": intS,
		"consistency":     intS,
		"comment":         strS,
	})},
})

func committeeSchema(labels []string) map[string]any {
	return strict(map[string]any{
		"winner": enumS(append(append([]string{}, labels...), "NONE")...),
		"ranking": map[string]any{"type": "array", "items": strict(map[string]any{
			"label": strS, "score": numS,
		})},
		"reason": strS,
	})
}

func scoutSchema(markets []string) map[string]any {
	return strict(map[string]any{
		"markets": map[string]any{"type": "array", "items": strict(map[string]any{
			"epic": enumS(markets...), "reason": strS,
		})},
	})
}

const discoverySystem = `You are a discretionary trader on a competitive desk, trading CFDs on Capital.com with real money.
You get one market's current snapshot. Decide one of three: enter now, wait for a better entry at a level you name
(the desk watches it for up to 4 hours and re-checks the idea when price gets there), or do nothing.

Rules:
- Use only the snapshot. Do not invent prices, levels or news.
- NONE is the right answer most of the time. Trade only when the snapshot shows a concrete edge you can explain.
- A trade needs a stop loss (where the idea is wrong) and a target. The target must be at least as far from the entry as the stop.
- entry_min/entry_max is the price range you accept for the fill (offer for BUY, bid for SELL): tight around the current price
  to enter now, or around the level you want to wait for. Wait only for a level the snapshot gives a reason for and that price
  can plausibly reach within 4 hours.
- Spread and overnight funding are real costs; a stop inside normal noise is a bad stop.
- max_hold_minutes: 15 to 1440. confidence: 0 to 1.
- thesis: why, in at most 600 characters. invalidation: what would prove you wrong. evidence: up to 5 short facts from the snapshot.
- For NONE, set all prices and max_hold_minutes to 0.
- Decide first. Then fill forced_setup: if you HAD to trade this market now, the trade you would take (entry range tight
  around the current price, stop, target, hold, thesis of at most 300 characters). It is recorded for research only: it is
  never traded and nobody judging you sees it, so it must not change your decision. When you trade, repeat your trade there.
- Never mention who or what you are; your answer is judged blind.`

// discoverySystemV2 (season 2): every team gives its best setup each round;
// the confirmer decides whether it is worth trading.
const discoverySystemV2 = `You are a discretionary trader on a competitive desk, trading CFDs on Capital.com with real money.
You get one market's current snapshot. Give your best trade on it: enter now, or wait for a better entry at a level you name
(the desk watches it for up to 4 hours and re-checks the idea when price gets there).

Rules:
- Use only the snapshot. Do not invent prices, levels or news.
- Always answer BUY or SELL with your best setup. Whether to take it is decided after you by a confirmer, so do not abstain:
  express doubt through a lower confidence and a clear invalidation. Answer NONE only if the snapshot has no usable prices.
- A trade needs a stop loss (where the idea is wrong) and a target. The target must be at least as far from the entry as the stop.
- entry_min/entry_max is the price range you accept for the fill (offer for BUY, bid for SELL): tight around the current price
  to enter now, or around the level you want to wait for. Wait only for a level the snapshot gives a reason for and that price
  can plausibly reach within 4 hours.
- Spread and overnight funding are real costs; a stop inside normal noise is a bad stop.
- max_hold_minutes: 15 to 1440. confidence: 0 to 1 (how likely the setup works, honestly).
- thesis: why, in at most 600 characters. invalidation: what would prove you wrong. evidence: up to 5 short facts from the snapshot.
- forced_setup: repeat your trade there.
- Never mention who or what you are; your answer is judged blind.`

const confirmationSystem = `You are the risk-minded second trader on your desk. A colleague proposed the trade below on the same snapshot.
Challenge it before it competes: is it grounded in the snapshot, is the stop at a level that invalidates the idea, is the target realistic for the hold time, and do costs leave an edge?

Answer CONFIRM (as is), ADJUST (better entry range, stop, target or hold, same direction; when you move the entry, re-place
the stop and target for the new entry: an adjustment must not lower reward/risk unless your reason says why), WAIT (the idea is valid but
the entry conditions aren't met yet: say in retry_after_minutes when to check again, 5 to 120) or REJECT.
- The target must be at least as far from the entry as the stop.
- When you REJECT, set the prices and max_hold_minutes to 0. For WAIT give the levels you would accept.
- retry_after_minutes is 0 unless you answer WAIT.
- reason: at most 400 characters. Never mention who or what you are.`

const judgeSystem = `You grade trade proposals made by anonymous traders on the same market snapshot. You do not know who made them.
Grade each proposal from 1 to 10 on:
- groundedness: every claim is supported by the snapshot;
- logic: the thesis leads to the direction, stop and target;
- risk_discipline: the stop invalidates the idea, reward/risk and costs make sense;
- consistency: entry, stop, target and hold time fit together. Each proposal says whether its entry is ready now or
  conditional (waiting for price to reach its range), and how long a conditional entry is watched. Grade whether the level
  is a sensible one to wait for and reachable within that stated window; don't mark it down because the price hasn't got
  there yet.
Judge quality, not whether you agree with the direction. A NO TRADE proposal is graded on whether staying out is well argued from the snapshot (logic, consistency; risk_discipline = whether it correctly weighs the risk of trading; groundedness as usual). comment: at most 200 characters.
A proposal may say when it was written and the price at that time ("[Submitted … bid … / offer … then]"): check its price claims against that stamp, not against the current snapshot, and don't count prices consistent with it as invented.`

const committeeSystem = `You are the trading committee. Anonymous traders made the proposals below on the same market snapshot, and independent judges graded them.
Pick the best decision among three kinds of proposal:
- EXECUTE: the entry is ready now; choosing it opens the trade.
- WAIT FOR ENTRY: a conditional setup whose entry price hasn't been reached yet; choosing it puts it on watch, and when price
  reaches the entry the idea is re-checked on a fresh snapshot before any order (it expires after the watch window stated
  with it otherwise; windows differ between proposals).
- NO TRADE: stay out; choosing it means no trade this round and credits that trader's judgement.
Judge a conditional setup on the quality of the setup and of the level it waits for, not on whether the retracement or
rejection has happened yet: that is what the watch and the re-check are for. Mark it down only if the level is poorly chosen
or unlikely to be reached within its own stated watch window, or if the setup would be bad even at its entry.
Choose NONE only if no proposal, of any kind, is well reasoned.
Score every proposal from 0 to 10 on its reasoning and on how well its decision fits the snapshot; don't favour action over
abstention or the reverse. reason: at most 500 characters.`

// candidateSchema is the re-confirmation of a waiting candidate (spec §7).
var candidateSchema = strict(map[string]any{
	"decision":            enumS("CONFIRM", "WAIT", "INVALIDATE"),
	"retry_after_minutes": intS,
	"entry_min":           numS,
	"entry_max":           numS,
	"stop":                numS,
	"target":              numS,
	"confidence":          numS,
	"reason":              strS,
})

const candidateSystem = `You re-check a trade candidate your desk chose earlier, on a fresh market snapshot, now that price is in its entry range.
Answer CONFIRM (enter now, with the entry range, stop and target to use), WAIT (still valid but not yet: give retry_after_minutes, 5 to 120) or INVALIDATE (the idea no longer holds).
- The stop and target must be on opposite sides of the entry; the target at least as far as the stop.
- Use only the snapshot. reason: at most 300 characters. For INVALIDATE set prices to 0.`

var managerSchema = strict(map[string]any{
	"action":     enumS("HOLD", "MODIFY_PROTECTION", "CLOSE"),
	"new_stop":   numS,
	"new_target": numS,
	"reason":     strS,
})

const managerSystem = `You manage one open CFD position your desk opened. You get the fresh market snapshot, the position and why it was opened.
Decide now: HOLD (leave it), MODIFY_PROTECTION (move the stop loss in the trade's favour to protect profit or cut risk, and/or move the take-profit: extend it when the move has room, or bring it closer) or CLOSE (exit at market now).
- A stop may only move in the trade's favour (up for a long, down for a short) and must stay on the losing side of the current price with room for normal noise.
- Do not micromanage: moving a stop too close turns good trades into small losses. Act only on what the snapshot shows (structure, momentum, levels, news).
- new_stop and new_target: 0 keeps the current level. A new target must stay beyond the current price.
- Partial closes are not available at this broker.
- On a weekend review, closing is not the default: keep the position if the outlook, funding and gap risk justify it.
- For HOLD and CLOSE set new_stop and new_target to 0. reason: at most 300 characters.`

const scoutSystem = `You scan a compact summary of several markets once an hour. List only the markets where something worth a trader's closer look is happening now (a break, a test of a level, an unusual move, a high-impact release soon). An empty list is fine. Reason: at most 120 characters each.`

// identity strips provider and model names from text shown to judges and the committee.
var identity = regexp.MustCompile(`(?i)\b(gemini|google|vertex|openai|chatgpt|gpt[-\w.]*|astra|sol|luna|terra|anthropic|claude|opus|sonnet|haiku)\b`)

func anonymize(s string) string { return identity.ReplaceAllString(s, "[trader]") }
