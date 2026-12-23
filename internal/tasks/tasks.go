// Package tasks schedules delayed work with Cloud Tasks (spec §7: a WAIT
// decision schedules the candidate's next review at that time).
package tasks

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
)

type Scheduler struct {
	Queue   string // projects/P/locations/L/queues/Q
	BaseURL string // the service receiving the tasks, e.g. https://tradingfloor.codetrend.com
	Token   string // bearer token the internal endpoints expect
	API     string // https://cloudtasks.googleapis.com, overridable in tests
	HTTP    *http.Client
}

func New(ctx context.Context, queue, baseURL, token string) (*Scheduler, error) {
	ts, err := google.DefaultTokenSource(ctx, "https://www.googleapis.com/auth/cloud-platform")
	if err != nil {
		return nil, err
	}
	hc := oauth2.NewClient(ctx, ts)
	hc.Timeout = 20 * time.Second
	return &Scheduler{Queue: queue, BaseURL: baseURL, Token: token, API: "https://cloudtasks.googleapis.com", HTTP: hc}, nil
}

// At asks Cloud Tasks to POST path on the service at time at.
func (s *Scheduler) At(ctx context.Context, at time.Time, path string) error {
	if s == nil {
		return nil
	}
	body, _ := json.Marshal(map[string]any{"task": map[string]any{
		"scheduleTime": at.UTC().Format(time.RFC3339),
		"httpRequest": map[string]any{"url": s.BaseURL + path, "httpMethod": "POST",
			"headers": map[string]string{"Authorization": "Bearer " + s.Token}},
	}})
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, s.API+"/v2/"+s.Queue+"/tasks", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return fmt.Errorf("cloud tasks: HTTP %d: %s", resp.StatusCode, b)
	}
	return nil
}
