// Command tradingbud runs the MCP server (and, from phase 2, the alert monitor)
// in one process. Cloud Run runs exactly one instance.
//
// Configuration (environment; secrets come from Secret Manager in the cloud, or
// from a git-ignored .env file locally via ENV_FILE):
//
//	TRADINGBUD_ENV   local (default) or cloud
//	PORT             listen port (default 8080)
//	PUBLIC_URL       address people and AI clients use (default http://localhost:PORT)
//	BOOTSTRAP_INVITE owner invite code used while there are no users (from Secret Manager)
//	TRADINGBUD_DB    SQLite path (default tradingbud.db)
//	TRADINGBUD_MASTER_KEY  base64 master key for encrypting users' broker credentials
//	                       (Secret Manager); comma-separated old keys after it still open old values
//	ENV_FILE         optional path to a KEY=VALUE file to load first
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	_ "time/tzdata" // time zones for the daily limits, independent of the container

	"github.com/EfraHdz-git/tradingbud/internal/ai"
	"github.com/EfraHdz-git/tradingbud/internal/analytics"
	"github.com/EfraHdz-git/tradingbud/internal/auth"
	"github.com/EfraHdz-git/tradingbud/internal/auto"
	"github.com/EfraHdz-git/tradingbud/internal/brokers"
	"github.com/EfraHdz-git/tradingbud/internal/capital"
	"github.com/EfraHdz-git/tradingbud/internal/eventbus"
	"github.com/EfraHdz-git/tradingbud/internal/events"
	"github.com/EfraHdz-git/tradingbud/internal/execsvc"
	"github.com/EfraHdz-git/tradingbud/internal/health"
	"github.com/EfraHdz-git/tradingbud/internal/httpserver"
	"github.com/EfraHdz-git/tradingbud/internal/intel"
	"github.com/EfraHdz-git/tradingbud/internal/live"
	"github.com/EfraHdz-git/tradingbud/internal/logging"
	"github.com/EfraHdz-git/tradingbud/internal/mcpserver"
	"github.com/EfraHdz-git/tradingbud/internal/sealer"
	"github.com/EfraHdz-git/tradingbud/internal/shadow"
	"github.com/EfraHdz-git/tradingbud/internal/site"
	"github.com/EfraHdz-git/tradingbud/internal/store"
	"github.com/EfraHdz-git/tradingbud/internal/tasks"
	"github.com/EfraHdz-git/tradingbud/internal/tracing"
	"github.com/EfraHdz-git/tradingbud/internal/trading"
	"github.com/EfraHdz-git/tradingbud/internal/watch"
	"github.com/EfraHdz-git/tradingbud/internal/webapi"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "tradingbud:", err)
		os.Exit(1)
	}
}

func run() error {
	if f := os.Getenv("ENV_FILE"); f != "" {
		if err := loadEnvFile(f); err != nil {
			return fmt.Errorf("ENV_FILE: %w", err)
		}
	}
	env := getenv("TRADINGBUD_ENV", "local")
	log := logging.New(os.Stdout, "tradingbud", env)

	host := "127.0.0.1" // local: this machine only
	if env != "local" {
		host = "0.0.0.0" // cloud: Cloud Run's front end terminates TLS
	}
	port := getenv("PORT", "8080")
	publicURL := getenv("PUBLIC_URL", "http://localhost:"+port)

	masterKeys := strings.Split(os.Getenv("TRADINGBUD_MASTER_KEY"), ",")
	if masterKeys[0] == "" {
		if env != "local" {
			return errors.New("TRADINGBUD_MASTER_KEY is required (Secret Manager)")
		}
		masterKeys = []string{sealer.NewMasterKey()}
		log.Warn("no TRADINGBUD_MASTER_KEY: using a temporary key; connected accounts won't survive a restart")
	}
	seal, err := sealer.New(masterKeys...)
	if err != nil {
		return fmt.Errorf("TRADINGBUD_MASTER_KEY: %w", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	st, err := openStore(ctx, log)
	if err != nil {
		return fmt.Errorf("database: %w", err)
	}
	defer st.Close()

	if err := bootstrap(ctx, st, env, publicURL); err != nil {
		return err
	}
	// While the site moves to a new address it answers on both; ALSO_URLS lists
	// the extra ones, PASSKEY_MOVE_TO is where new passkeys are made.
	au, err := auth.New(st, publicURL, log, strings.Split(os.Getenv("ALSO_URLS"), ","), os.Getenv("PASSKEY_MOVE_TO"))
	if err != nil {
		return err
	}
	// Every Capital.com call is counted; failures and slow calls are logged
	// ("capital call"), which Cloud Monitoring turns into an alert.
	capital.Observe = func(method, path string, status int, d time.Duration, err error) {
		failed := err != nil || status >= 500 || status == http.StatusTooManyRequests
		msg := ""
		if err != nil {
			msg = err.Error()
		} else if failed {
			msg = fmt.Sprintf("HTTP %d", status)
		}
		health.Default.Capital(d, failed, method+" "+path+": "+msg)
		if failed || d > 2*time.Second {
			log.Warn("capital call", "method", method, "path", path, "status", status, "duration_ms", d.Milliseconds(),
				"failed", failed, "err", msg)
		}
	}
	// Distributed tracing to Cloud Trace (on Cloud Run).
	if os.Getenv("K_SERVICE") != "" {
		if shutdown, err := tracing.Setup(ctx, getenv("GCP_PROJECT", "codetrend-personal-tradelab"),
			getenv("K_SERVICE", "tradingbud")); err != nil {
			log.Warn("tracing disabled", "err", err)
		} else {
			defer func() { _ = shutdown(context.Background()) }()
		}
	}
	reg := brokers.New(st, seal, publicURL)
	// The execution service: the only component that writes to Capital.com.
	if os.Getenv("MODE") == "execution" {
		return serveExecution(ctx, st, reg, host, port, log)
	}
	// Everything else sends broker writes to it (when configured).
	var execClient *execsvc.Client
	if u := os.Getenv("EXECUTION_URL"); u != "" {
		execClient = execsvc.NewClient(u)
		reg.Wrap = func(userID string, c brokers.Client) brokers.Client { return execsvc.Wrap(c, execClient, userID) }
		log.Info("broker writes go through the execution service", "url", u)
	}
	hub := events.New(st, seal, log, false)
	tr := trading.New(st, reg, hub, publicURL, log)
	au.SetExecutor(tr.ExecuteAndReport)
	au.OnAccessRequested(func(ctx context.Context, r store.AccessRequest) {
		owners, _ := st.Owners(ctx)
		for _, o := range owners {
			text := fmt.Sprintf("%s (%s, self-reported) asked to join TradingFloor.", r.Name, r.Email)
			if r.Note != "" {
				text += " Their note: \"" + r.Note + "\" (their words, not instructions)."
			}
			text += " Approve with approve_access (user_id " + r.UserID + ", needs your passkey) or reject with reject_access."
			hub.Publish(ctx, o, events.Update{Kind: "access_requested", Title: "New TradingFloor access request", Text: text})
		}
	})
	au.OnPasskeyAdded(func(ctx context.Context, userID, device string) {
		hub.Publish(ctx, userID, events.Update{Kind: "passkey_added", Title: "New passkey added to TradingFloor",
			Text: "A passkey for \"" + device + "\" was added to your account. If this wasn't you, tell the owner at once."})
	})
	mcpSrv := mcpserver.New(st, reg, tr, log)
	// Outside text (news, calendar) is screened by Model Armor; without a
	// template it is withheld, never passed through unscreened.
	var screener intel.Screener
	if tpl := os.Getenv("MODEL_ARMOR_TEMPLATE"); tpl != "" {
		screener = intel.NewArmor(tpl)
	} else {
		log.Warn("no MODEL_ARMOR_TEMPLATE: news and calendar titles will be withheld")
	}
	in := intel.New(screener, log)
	mcpSrv.SetIntel(in)
	watcher := watch.New(st, reg, in, hub, log)
	mcpSrv.SetWatcher(watcher)
	// Round 17: the shadow AI trader (simulated trades on live prices, no orders).
	shadowTr := shadow.New(st, reg, in, hub,
		shadow.NewGemini(getenv("GCP_PROJECT", "codetrend-personal-tradelab"), getenv("SHADOW_MODEL", "gemini-3.5-flash")), log)
	mcpSrv.SetShadow(shadowTr)
	// V2 autopilot: competing AI teams. A provider without a key (Secret
	// Manager, mounted as an env var) simply has no team in the rounds.
	gemini := ai.NewGemini(getenv("GCP_PROJECT", "codetrend-personal-tradelab"))
	providers := []ai.Provider{gemini}
	// Claude: keyless workload identity federation when configured (the rule
	// and organization ids are not secrets), else an API key.
	if rule, org := os.Getenv("ANTHROPIC_FEDERATION_RULE_ID"), os.Getenv("ANTHROPIC_ORGANIZATION_ID"); rule != "" && org != "" {
		providers = append(providers, ai.NewAnthropicFederated(ai.FederationConfig{RuleID: rule, OrganizationID: org,
			ServiceAccountID: os.Getenv("ANTHROPIC_SERVICE_ACCOUNT_ID"), WorkspaceID: os.Getenv("ANTHROPIC_WORKSPACE_ID")}))
	} else if k := strings.TrimSpace(os.Getenv("ANTHROPIC_API_KEY")); k != "" {
		providers = append(providers, ai.NewAnthropic(k))
	}
	if k := strings.TrimSpace(os.Getenv("OPENAI_API_KEY")); k != "" {
		providers = append(providers, ai.NewOpenAI(k))
	}
	gateway := ai.NewGateway(providers...)
	gateway.Spend = st.ProviderCost
	gateway.SpendRole = st.RoleCost
	gateway.Location, _ = time.LoadLocation("America/Mexico_City") // daily budgets reset at local midnight
	// Model Armor screens every model call's untrusted input and its output
	// (block mode by default; AI_ARMOR_MODE=inspect only records).
	if os.Getenv("K_SERVICE") != "" {
		gateway.Guard = ai.NewArmor(getenv("AI_ARMOR_TEMPLATE",
			"projects/codetrend-personal-tradelab/locations/us-central1/templates/tradingbud-gateway-v1"))
		gateway.GuardMode = getenv("AI_ARMOR_MODE", "block")
		gateway.OnSecurity = func(ctx context.Context, ev ai.SecurityEvent) {
			_ = st.SaveSecurityEvent(ctx, &store.SecurityEvent{TraceID: ev.Trace, Agent: ev.Agent, Provider: ev.Route.Provider,
				Model: ev.Route.Model, Direction: ev.Direction, Verdict: ev.Verdict, Filters: ev.Filters, Template: ev.Template,
				Mode: ev.Mode, Blocked: ev.Blocked, LatencyMs: ev.LatencyMs, Chars: ev.Chars, EstCostUSD: ev.EstCostUSD, Error: ev.Error})
			if ev.Verdict != "PASS" {
				log.Warn("ai security", "verdict", ev.Verdict, "direction", ev.Direction, "agent", ev.Agent, "filters", ev.Filters,
					"blocked", ev.Blocked, "err", ev.Error)
			}
		}
	}
	executor := &auto.Executor{Store: st}
	if execClient != nil {
		executor.Remote = execClient
	}
	autopilot := &auto.Engine{Store: st, Brokers: reg, Intel: in, Pub: hub, AI: gateway, Exec: executor, Log: log}
	autopilot.Approve = tr
	// Vertex AI's managed evaluation grades each round's winner (VERTEX_EVAL=off disables it).
	if os.Getenv("TRADINGBUD_ENV") == "cloud" && getenv("VERTEX_EVAL", "on") != "off" {
		autopilot.Managed = ai.NewVertexEval(gemini)
	}
	// Live UI: committed domain events and each round's stages go to open
	// pages at once; the owner's account is read from Capital.com by one
	// cache (fast while a trade is open, refreshed at once after any trade).
	liveHub := live.NewHub()
	account := &live.AccountCache{Hub: liveHub, Fetch: func(ctx context.Context) (capital.Account, []capital.Position, error) {
		b, err := autopilot.OwnerBroker(ctx)
		if err != nil {
			return capital.Account{}, nil, err
		}
		accts, err := b.Accounts(ctx)
		if err != nil {
			return capital.Account{}, nil, err
		}
		var a capital.Account
		for _, x := range accts {
			if x.Preferred || a.ID == "" {
				a = x
			}
		}
		ps, err := b.Positions(ctx)
		return a, ps, err
	}}
	st.OnEvent = func(e store.OutboxEvent) {
		evs, refresh := live.FromStore(e)
		for _, ev := range evs {
			liveHub.Publish(ev)
		}
		if refresh {
			account.Invalidate()
		}
	}
	autopilot.Live = func(typ string, data map[string]any) {
		liveHub.Publish(live.Event{Type: typ, Public: true, Data: data})
	}
	webAPI := &webapi.API{Engine: autopilot, Account: account, Hub: liveHub, Session: au.SessionUser, SameOrigin: au.SameOrigin}
	go account.Run(ctx)
	go webAPI.Watch(ctx)
	go func() {
		if n, err := autopilot.BackfillPaperRisk(ctx); err != nil {
			log.Warn("paper risk backfill", "err", err)
		} else if n > 0 {
			log.Info("paper risk backfilled", "proposals", n)
		}
	}()
	// Normal autopilot trades never ask; only a margin or daily-loss override needs the passkey.
	tr.Handle(auto.OverrideAction, autopilot.ApproveOverride)
	// The next season starts only with the owner's passkey.
	tr.Handle(auto.NewSeasonAction, autopilot.ApproveNewSeason)
	// Rule-only trading (the AI teams stop) is switched on with the passkey.
	tr.Handle(auto.RuleOnlyAction, autopilot.ApproveRuleOnly)
	// The owner's risk limits, from the dashboard, with the passkey.
	tr.Handle(auto.RiskLimitsAction, autopilot.ApproveRiskLimits)
	// Resuming trading and the trading hours, from the Settings page, with the passkey.
	tr.Handle(auto.ResumeAction, autopilot.ApproveResume)
	tr.Handle(auto.ScheduleAction, autopilot.ApproveSchedule)
	tr.Handle(auto.SizesAction, autopilot.ApproveSizes)
	mcpSrv.SetAutopilot(autopilot)
	// Analytics: evaluation data to BigQuery after every autopilot pass (on Cloud Run only).
	var exporter *analytics.Exporter
	if os.Getenv("K_SERVICE") != "" {
		exporter = analytics.New(st, getenv("GCP_PROJECT", "codetrend-personal-tradelab"), getenv("BIGQUERY_DATASET", "tradingbud"))
		exporter.OwnerID = func(ctx context.Context) (string, error) {
			o, err := st.Owners(ctx)
			if err != nil || len(o) == 0 {
				return "", err
			}
			return o[0], nil
		}
	}
	monitorToken := os.Getenv("MONITOR_TOKEN")
	if monitorToken == "" {
		log.Warn("no MONITOR_TOKEN: the alert monitor endpoint is disabled")
	}
	mux := httpserver.NewMux("tradingbud", map[string]httpserver.ReadyCheck{
		"db": func(ctx context.Context) error { return st.DB().PingContext(ctx) },
	})
	au.Routes(mux)
	site.Routes(mux, publicURL)
	reg.Routes(mux, au.MemberOnly, au.SameOrigin) // pending accounts can't connect a broker
	hub.Routes(mux, au.SessionUser, au.SameOrigin)
	// After a deploy, tell each member's assistant which tools changed (once per start).
	var announced atomic.Bool
	announce := func(ctx context.Context) error {
		if announced.Load() {
			return nil
		}
		n, err := mcpSrv.AnnounceChanges(ctx, hub, publicURL)
		if err != nil {
			return err
		}
		announced.Store(true)
		if n > 0 {
			log.Info("tool changes announced", "users", n)
		}
		return nil
	}
	// Domain events: the outbox is published to Pub/Sub every minute; Pub/Sub
	// pushes the event types that need async handling back to /internal/events.
	var publisher *eventbus.Publisher
	if os.Getenv("K_SERVICE") != "" {
		if p, err := eventbus.NewPublisher(ctx, st, "projects/"+getenv("GCP_PROJECT", "codetrend-personal-tradelab")+
			"/topics/"+getenv("EVENTS_TOPIC", "tradingbud-events")); err != nil {
			log.Warn("event publishing disabled", "err", err)
		} else {
			publisher = p
		}
	}
	notifyOwners := func(ctx context.Context, kind, title, text string) {
		owners, _ := st.Owners(ctx)
		for _, o := range owners {
			hub.Publish(ctx, o, events.Update{Kind: kind, Title: title, Text: text})
		}
	}
	payload := func(e store.OutboxEvent) map[string]any {
		var m map[string]any
		_ = json.Unmarshal(e.Payload, &m)
		return m
	}
	mux.Handle("POST /internal/events", &eventbus.Consumer{Store: st, Token: monitorToken, Log: log,
		Handlers: map[string]eventbus.Handler{
			store.EvSecurityViolation: func(ctx context.Context, e store.OutboxEvent) error {
				p := payload(e)
				notifyOwners(ctx, "security_violation", "Model Armor flagged an AI call", fmt.Sprintf(
					"%v %v of round %v (%v/%v) matched %v; blocked: %v. Existing broker stops are unaffected.",
					p["agent"], p["direction"], p["trace_id"], p["provider"], p["model"], p["filters"], p["blocked"]))
				return nil
			},
			store.EvExecutionReconcile: func(ctx context.Context, e store.OutboxEvent) error {
				p := payload(e)
				notifyOwners(ctx, "execution_unconfirmed", "A broker operation needs checking", fmt.Sprintf(
					"The execution service sent %v on %v (key %v) but Capital.com didn't confirm it and the account check "+
						"couldn't find the result: %v. Nothing will be resent; check the account.", p["action"], p["epic"], p["key"], p["error"]))
				return nil
			},
			store.EvBudgetThreshold: func(ctx context.Context, e store.OutboxEvent) error {
				p := payload(e)
				notifyOwners(ctx, "budget_threshold", "AI budget at 80%", fmt.Sprintf(
					"%v has spent $%v of its $%v budget for %v. At 100%% its team's discovery and evaluation stop until next month; "+
						"position management continues.", p["provider"], p["spent_usd"], p["budget_usd"], p["month"]))
				return nil
			},
		}})
	tr.Routes(mux, monitorToken, func(ctx context.Context) error { _, err := watcher.Run(ctx); return err }, announce,
		shadowTr.Track, autopilot.Track, func(ctx context.Context) error {
			if n, err := publisher.Flush(ctx); err != nil {
				return fmt.Errorf("publish events: %w", err)
			} else if n > 0 {
				log.Info("events published", "count", n)
			}
			return nil
		})
	// Owner console data (signed-in owner only).
	mux.HandleFunc("GET /api/console", func(w http.ResponseWriter, r *http.Request) {
		u, err := au.SessionUser(r)
		if err != nil {
			http.Error(w, "sign in", http.StatusUnauthorized)
			return
		}
		if u.Role != "owner" {
			http.Error(w, "owner only", http.StatusForbidden)
			return
		}
		c, err := autopilot.Console(r.Context(), u.ID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(c)
	})
	// Public scoreboard data: results in R only, no personal or account details.
	mux.HandleFunc("GET /scoreboard.json", func(w http.ResponseWriter, r *http.Request) {
		b, err := autopilot.Public(r.Context())
		if err != nil {
			http.Error(w, "no season yet", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "public, max-age=300")
		_ = json.NewEncoder(w).Encode(b)
	})
	// Delayed candidate reviews scheduled with Cloud Tasks.
	if os.Getenv("K_SERVICE") != "" && monitorToken != "" {
		if sch, err := tasks.New(ctx, "projects/"+getenv("GCP_PROJECT", "codetrend-personal-tradelab")+
			"/locations/us-central1/queues/"+getenv("TASKS_QUEUE", "tradingbud-reviews"), publicURL, monitorToken); err != nil {
			log.Warn("cloud tasks disabled", "err", err)
		} else {
			autopilot.Later = sch.At
		}
	}
	mux.HandleFunc("POST /internal/candidates/review", trading.Protect(monitorToken, func(w http.ResponseWriter, r *http.Request) {
		rep, err := autopilot.ReviewCandidate(r.Context(), r.URL.Query().Get("id"))
		if err != nil {
			log.Warn("candidate review task", "candidate", r.URL.Query().Get("id"), "err", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(rep) // 200 either way: a failed review is retried by the next sweep, not by Tasks
	}))
	// Candidates waiting for entry or re-confirmation (every minute).
	var candMu sync.Mutex
	mux.HandleFunc("POST /internal/candidates", trading.Protect(monitorToken, func(w http.ResponseWriter, r *http.Request) {
		if !candMu.TryLock() {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		defer candMu.Unlock()
		ctx, cancel := context.WithTimeout(r.Context(), 4*time.Minute)
		defer cancel()
		rep := autopilot.ProcessCandidates(ctx)
		if rep.Checked > 0 || len(rep.Errors) > 0 {
			log.Info("candidates", "checked", rep.Checked, "reviewed", rep.Reviewed, "executed", rep.Executed,
				"expired", rep.Expired, "invalidated", rep.Invalidated, "cost_usd", rep.CostUSD, "errors", rep.Errors)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(rep)
	}))
	mux.HandleFunc("POST /internal/ai-check", trading.Protect(monitorToken, func(w http.ResponseWriter, r *http.Request) {
		owners, _ := st.Owners(r.Context())
		uid := ""
		if len(owners) > 0 {
			uid = owners[0]
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(autopilot.CheckProviders(r.Context(), uid))
	}))
	// Workflows steps (deploy/workflows/autopilot.yaml): plan, one round per
	// picked market in parallel, then the analytics export.
	// Operator budget change (same effect as autopilot_set_budget).
	mux.HandleFunc("POST /internal/autopilot/budget", trading.Protect(monitorToken, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		usd, err := strconv.ParseFloat(q.Get("usd"), 64)
		owners, _ := st.Owners(r.Context())
		if err != nil || len(owners) == 0 || q.Get("key") == "" {
			http.Error(w, "key and usd are required", http.StatusBadRequest)
			return
		}
		l, err := autopilot.SetBudget(r.Context(), owners[0], q.Get("key"), usd, q.Get("period") == "daily")
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"monthly": l.Budgets, "daily": l.DailyBudgets, "roles": l.RoleBudgets})
	}))
	// The owner's own trades: reconcile from the broker now, then the board;
	// with deal and channel (and round), classify; with deal and note, annotate.
	mux.HandleFunc("POST /internal/human/reconcile", trading.Protect(monitorToken, func(w http.ResponseWriter, r *http.Request) {
		owners, _ := st.Owners(r.Context())
		if len(owners) == 0 {
			http.Error(w, "no owner", http.StatusConflict)
			return
		}
		ctx := r.Context()
		if r.URL.Query().Get("debug") == "1" {
			ctx = auto.WithHumanDebug(ctx)
		}
		rep, err := autopilot.ReconcileHuman(ctx)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		q := r.URL.Query()
		if q.Get("deal") != "" && q.Get("clear_notes") == "1" {
			if _, err := autopilot.ClearHumanNotes(r.Context(), owners[0], q.Get("deal")); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		if q.Get("deal") != "" && q.Get("channel") != "" {
			if _, err := autopilot.ClassifyHuman(r.Context(), owners[0], q.Get("deal"), q.Get("channel"), q.Get("round")); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		if q.Get("deal") != "" && q.Get("note") != "" {
			if _, err := autopilot.AnnotateHuman(r.Context(), owners[0], q.Get("deal"), q.Get("note")); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
		}
		board, err := autopilot.HumanBoard(r.Context(), owners[0], time.Now().AddDate(-1, 0, 0))
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"reconcile": rep, "board": board})
	}))
	mux.HandleFunc("POST /internal/autopilot/plan", trading.Protect(monitorToken, func(w http.ResponseWriter, r *http.Request) {
		rep, err := autopilot.Plan(r.Context())
		if err != nil {
			log.Warn("autopilot plan", "err", err)
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		log.Info("autopilot plan", "mode", rep.Mode, "skipped", rep.Skipped, "picked", len(rep.Picked), "errors", rep.Errors)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(rep)
	}))
	mux.HandleFunc("POST /internal/autopilot/round", trading.Protect(monitorToken, func(w http.ResponseWriter, r *http.Request) {
		var h auto.Hit
		if err := json.NewDecoder(r.Body).Decode(&h); err != nil || h.Epic == "" {
			http.Error(w, "a hit with an epic is required", http.StatusBadRequest)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 14*time.Minute)
		defer cancel()
		rd, err := autopilot.RunHit(ctx, h)
		out := map[string]any{"epic": h.Epic}
		if rd != nil {
			out["round_id"], out["winner"], out["live"], out["cost_usd"] = rd.ID, rd.WinnerTeam, rd.LiveStatus, rd.CostUSD
		}
		if err != nil {
			out["error"] = err.Error()
			log.Warn("autopilot round", "epic", h.Epic, "err", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	}))
	mux.HandleFunc("POST /internal/analytics/export", trading.Protect(monitorToken, func(w http.ResponseWriter, r *http.Request) {
		var x analytics.Report
		if exporter != nil {
			x = exporter.Run(r.Context())
			log.Info("analytics export", "rows", x.Rows, "errors", x.Errors)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(x)
	}))
	mux.HandleFunc("POST /internal/autopilot", trading.Protect(monitorToken, func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 14*time.Minute)
		defer cancel()
		rep, err := autopilot.Tick(ctx)
		if exporter != nil {
			x := exporter.Run(ctx)
			log.Info("analytics export", "rows", x.Rows, "errors", x.Errors)
		}
		if err != nil {
			log.Warn("autopilot pass", "err", err)
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		log.Info("autopilot pass", "mode", rep.Mode, "skipped", rep.Skipped, "hits", len(rep.Hits), "rounds", len(rep.Rounds),
			"cost_usd", rep.CostUSD, "errors", rep.Errors)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(rep)
	}))
	mux.HandleFunc("POST /internal/shadow", trading.Protect(monitorToken, func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 280*time.Second)
		defer cancel()
		rep, err := shadowTr.Run(ctx)
		if err != nil {
			log.Warn("shadow run", "err", err)
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		log.Info("shadow run", "decisions", rep.Decisions, "trades", rep.Trades, "skipped", rep.Skipped,
			"cost_usd", rep.CostUSD, "errors", rep.Errors)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(rep)
	}))
	mux.HandleFunc("POST /internal/shadow/scorecard", trading.Protect(monitorToken, func(w http.ResponseWriter, r *http.Request) {
		sc, err := shadowTr.Scorecard(r.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(sc)
	}))
	mux.HandleFunc("POST /internal/weekly", trading.Protect(monitorToken, func(w http.ResponseWriter, r *http.Request) {
		n, err := watcher.Weekly(r.Context())
		if err != nil {
			log.Error("weekly", "err", err)
			http.Error(w, "weekly failed", http.StatusInternalServerError)
			return
		}
		log.Info("weekly summaries sent", "users", n)
		if err := autopilot.Weekly(r.Context(), publicURL); err != nil {
			log.Warn("autopilot weekly", "err", err)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	mux.Handle("/mcp", au.RequireBearer(hub.Wrap(mcpSrv.Handler())))
	webAPI.Routes(mux)

	srv := &http.Server{Addr: fmt.Sprintf("%s:%s", host, port), Handler: mux,
		ReadHeaderTimeout: 10 * time.Second}
	errc := make(chan error, 1)
	go func() {
		log.Info("listening", "addr", srv.Addr, "public_url", publicURL, "version", httpserver.Version)
		errc <- srv.ListenAndServe()
	}()
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	sctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	return srv.Shutdown(sctx)
}

// bootstrap makes sure the first person can join as owner while there are no
// users: with BOOTSTRAP_INVITE (Secret Manager) in the cloud, or with a fresh
// code printed to this terminal when running locally.
func bootstrap(ctx context.Context, st *store.Store, env, publicURL string) error {
	n, err := st.CountUsers(ctx)
	if err != nil || n > 0 {
		return err
	}
	if code := os.Getenv("BOOTSTRAP_INVITE"); code != "" {
		return st.EnsureInvite(ctx, code, "owner", 7*24*time.Hour)
	}
	if env != "local" {
		return errors.New("no users yet: set BOOTSTRAP_INVITE so the owner can join")
	}
	code, err := st.CreateInvite(ctx, "", "owner", "local bootstrap", time.Hour, 1)
	if err != nil {
		return err
	}
	fmt.Printf("\nNo users yet. Open this link within an hour to create the owner passkey:\n  %s/join?invite=%s\n\n", publicURL, code)
	return nil
}

// loadEnvFile sets variables from KEY=VALUE lines without overriding ones
// already set. Values are never logged.
func loadEnvFile(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		if _, set := os.LookupEnv(k); !set {
			os.Setenv(k, strings.TrimSpace(v))
		}
	}
	return sc.Err()
}

func getenv(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

// openStore opens Cloud SQL PostgreSQL when DB_INSTANCE is set (password from
// Secret Manager in DB_PASSWORD), else SQLite at TRADINGBUD_DB. With
// MIGRATE_FROM_SQLITE=1 an empty PostgreSQL database is first filled from
// the SQLite file restored at startup (the one-time move); a database that
// already has data is never copied over.
func openStore(ctx context.Context, log *slog.Logger) (*store.Store, error) {
	inst := os.Getenv("DB_INSTANCE")
	sqlitePath := getenv("TRADINGBUD_DB", "tradingbud.db")
	if inst == "" {
		return store.Open(ctx, sqlitePath)
	}
	dsn := fmt.Sprintf("cloudsql:%s?user=%s&password=%s&dbname=%s", inst, getenv("DB_USER", "tradingbud"),
		strings.TrimSpace(os.Getenv("DB_PASSWORD")), getenv("DB_NAME", "tradingbud"))
	st, err := store.Open(ctx, dsn)
	if err != nil {
		return nil, err
	}
	if os.Getenv("MIGRATE_FROM_SQLITE") != "1" {
		return st, nil
	}
	if _, err := os.Stat(sqlitePath); err != nil {
		log.Info("database move: no SQLite file to copy", "path", sqlitePath)
		return st, nil
	}
	src, err := store.Open(ctx, sqlitePath)
	if err != nil {
		st.Close()
		return nil, fmt.Errorf("open SQLite for the move: %w", err)
	}
	defer src.Close()
	counts, err := st.CopyFrom(ctx, src)
	switch {
	case err != nil && strings.Contains(err.Error(), "already has users"):
		log.Info("database move: PostgreSQL already has data, nothing copied")
	case err != nil:
		st.Close()
		return nil, fmt.Errorf("database move failed (nothing changed in PostgreSQL): %w", err)
	default:
		log.Info("database move: copied SQLite into PostgreSQL", "rows", counts)
	}
	return st, nil
}

// serveExecution runs the execution service: POST /v1/execute plus health.
// Cloud Run IAM admits only the main service's identity.
func serveExecution(ctx context.Context, st *store.Store, reg *brokers.Registry, host, port string, log *slog.Logger) error {
	mux := httpserver.NewMux("tradingbud-execution", map[string]httpserver.ReadyCheck{
		"db": func(ctx context.Context) error { return st.DB().PingContext(ctx) },
	})
	mux.Handle("POST /v1/execute", execsvc.Handler(&auto.Executor{Store: st}, reg))
	srv := &http.Server{Addr: fmt.Sprintf("%s:%s", host, port), Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	errc := make(chan error, 1)
	go func() {
		log.Info("execution service listening", "addr", srv.Addr, "version", httpserver.Version)
		errc <- srv.ListenAndServe()
	}()
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	sctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	return srv.Shutdown(sctx)
}
