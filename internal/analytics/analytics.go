// Package analytics copies TradingFloor's evaluation data to BigQuery, so
// teams, roles, models, costs and latency can be compared with SQL.
//
// Rows are appended as versions: a changed row (a proposal that closed, a
// round that went live) is inserted again with its new updated_at. The
// views in deploy/bigquery pick the latest version of each id.
package analytics

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/EfraHdz-git/tradingbud/internal/store"
)

type Exporter struct {
	Store   *store.Store
	Project string
	Dataset string
	BaseURL string // https://bigquery.googleapis.com, overridable in tests
	HTTP    *http.Client
	TokenFn func(ctx context.Context) (string, error)

	mu      sync.Mutex
	known   map[string]map[string]bool // table -> columns already in BigQuery
	OwnerID func(ctx context.Context) (string, error)
}

func New(st *store.Store, project, dataset string) *Exporter {
	x := &Exporter{Store: st, Project: project, Dataset: dataset, BaseURL: "https://bigquery.googleapis.com",
		HTTP: &http.Client{Timeout: 60 * time.Second}, known: map[string]map[string]bool{}}
	x.TokenFn = metadataToken(x.HTTP)
	return x
}

func metadataToken(hc *http.Client) func(ctx context.Context) (string, error) {
	var mu sync.Mutex
	var tok string
	var exp time.Time
	return func(ctx context.Context) (string, error) {
		mu.Lock()
		defer mu.Unlock()
		if tok != "" && time.Now().Before(exp) {
			return tok, nil
		}
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet,
			"http://metadata.google.internal/computeMetadata/v1/instance/service-accounts/default/token", nil)
		req.Header.Set("Metadata-Flavor", "Google")
		resp, err := hc.Do(req)
		if err != nil {
			return "", err
		}
		defer resp.Body.Close()
		var t struct {
			AccessToken string `json:"access_token"`
			ExpiresIn   int    `json:"expires_in"`
		}
		if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&t) != nil || t.AccessToken == "" {
			return "", fmt.Errorf("metadata token: HTTP %d", resp.StatusCode)
		}
		tok, exp = t.AccessToken, time.Now().Add(time.Duration(t.ExpiresIn)*time.Second-time.Minute)
		return tok, nil
	}
}

func (x *Exporter) call(ctx context.Context, method, path string, body, out any) (int, error) {
	tok, err := x.TokenFn(ctx)
	if err != nil {
		return 0, err
	}
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequestWithContext(ctx, method, x.BaseURL+"/bigquery/v2/projects/"+x.Project+path, rd)
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/json")
	resp, err := x.HTTP.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 300 {
		msg := string(data)
		if len(msg) > 300 {
			msg = msg[:300]
		}
		return resp.StatusCode, fmt.Errorf("bigquery %s %s: HTTP %d: %s", method, path, resp.StatusCode, msg)
	}
	if out != nil {
		_ = json.Unmarshal(data, out)
	}
	return resp.StatusCode, nil
}

var bqType = map[string]string{"INT": "INT64", "FLOAT": "FLOAT64", "TEXT": "STRING", "TIME": "TIMESTAMP", "JSON": "JSON"}

type field struct {
	Name string `json:"name"`
	Type string `json:"type"`
	Mode string `json:"mode,omitempty"`
}

// ensure creates the table, or adds columns a newer migration introduced.
func (x *Exporter) ensure(ctx context.Context, table string, cols []store.Column) error {
	x.mu.Lock()
	known := x.known[table]
	x.mu.Unlock()
	missing := false
	for _, c := range cols {
		if !known[c.Name] {
			missing = true
		}
	}
	if !missing {
		return nil
	}
	var cur struct {
		Schema struct {
			Fields []field `json:"fields"`
		} `json:"schema"`
	}
	status, err := x.call(ctx, http.MethodGet, "/datasets/"+x.Dataset+"/tables/"+table, nil, &cur)
	have := map[string]bool{}
	for _, f := range cur.Schema.Fields {
		have[f.Name] = true
	}
	fields := append([]field{}, cur.Schema.Fields...)
	for _, c := range cols {
		if !have[c.Name] {
			fields = append(fields, field{Name: c.Name, Type: bqType[c.Kind], Mode: "NULLABLE"})
			have[c.Name] = true
		}
	}
	switch {
	case status == http.StatusNotFound:
		body := map[string]any{
			"tableReference":   map[string]string{"projectId": x.Project, "datasetId": x.Dataset, "tableId": table},
			"schema":           map[string]any{"fields": fields},
			"timePartitioning": map[string]string{"type": "MONTH", "field": "created_at"},
			"clustering":       map[string]any{"fields": []string{"id"}},
		}
		if _, err := x.call(ctx, http.MethodPost, "/datasets/"+x.Dataset+"/tables", body, nil); err != nil {
			return err
		}
	case err != nil:
		return err
	case len(fields) > len(cur.Schema.Fields):
		if _, err := x.call(ctx, http.MethodPatch, "/datasets/"+x.Dataset+"/tables/"+table,
			map[string]any{"schema": map[string]any{"fields": fields}}, nil); err != nil {
			return err
		}
	}
	x.mu.Lock()
	x.known[table] = have
	x.mu.Unlock()
	return nil
}

// Report says what one export pass did.
type Report struct {
	Rows   map[string]int `json:"rows"`
	Errors []string       `json:"errors,omitempty"`
}

const batch = 500

// Run exports every table's new and changed rows since its watermark.
func (x *Exporter) Run(ctx context.Context) Report {
	rep := Report{Rows: map[string]int{}}
	if x == nil || x.Project == "" {
		return rep
	}
	uid := ""
	if x.OwnerID != nil {
		uid, _ = x.OwnerID(ctx)
	}
	marks := map[string]int64{}
	if uid != "" {
		_, _ = x.Store.Setting(ctx, uid, "analytics_watermarks", &marks)
	}
	for table := range store.ExportTables {
		since := marks[table]
		for {
			cols, rows, newest, err := x.Store.ExportRows(ctx, table, since, batch)
			if err != nil {
				rep.Errors = append(rep.Errors, table+": "+err.Error())
				break
			}
			// Tables are created even before they have rows, so views can exist.
			if err := x.ensure(ctx, table, cols); err != nil {
				rep.Errors = append(rep.Errors, table+": "+err.Error())
				break
			}
			if len(rows) == 0 {
				break
			}
			if err := x.insert(ctx, table, rows); err != nil {
				rep.Errors = append(rep.Errors, table+": "+err.Error())
				break
			}
			rep.Rows[table] += len(rows)
			// The next pass starts at the newest second seen: rows changed in
			// that same second are sent again (insertId and the views dedupe),
			// never missed.
			marks[table] = newest
			if len(rows) < batch || newest <= since {
				break
			}
			since = newest
		}
	}
	if uid != "" {
		_ = x.Store.PutSetting(ctx, uid, "analytics_watermarks", marks)
	}
	return rep
}

func (x *Exporter) insert(ctx context.Context, table string, rows []map[string]any) error {
	type row struct {
		InsertID string         `json:"insertId"`
		JSON     map[string]any `json:"json"`
	}
	body := struct {
		Rows []row `json:"rows"`
	}{}
	for _, r := range rows {
		id, _ := r["id"].(string)
		ver, _ := r[store.ExportTables[table]].(string)
		body.Rows = append(body.Rows, row{InsertID: id + "@" + ver, JSON: r})
	}
	var out struct {
		InsertErrors []struct {
			Index  int `json:"index"`
			Errors []struct {
				Reason, Message string
			} `json:"errors"`
		} `json:"insertErrors"`
	}
	if _, err := x.call(ctx, http.MethodPost, "/datasets/"+x.Dataset+"/tables/"+table+"/insertAll", body, &out); err != nil {
		return err
	}
	if len(out.InsertErrors) > 0 {
		e := out.InsertErrors[0]
		msg := ""
		if len(e.Errors) > 0 {
			msg = e.Errors[0].Reason + ": " + e.Errors[0].Message
		}
		return fmt.Errorf("%d rows rejected (first: row %d %s)", len(out.InsertErrors), e.Index, msg)
	}
	return nil
}
