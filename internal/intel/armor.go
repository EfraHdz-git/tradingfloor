package intel

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Armor screens text with Google Cloud Model Armor (sanitizeUserPrompt:
// prompt injection, jailbreak and malicious URL filters), authenticating with
// the Cloud Run service account through the metadata server.
type Armor struct {
	Template string // projects/P/locations/L/templates/T
	http     *http.Client
	mu       sync.Mutex
	token    string
	tokenExp time.Time
	// for tests
	endpoint string
	tokenFn  func(ctx context.Context) (string, time.Duration, error)
}

func NewArmor(template string) *Armor {
	a := &Armor{Template: template, http: &http.Client{Timeout: 15 * time.Second}}
	if parts := strings.Split(template, "/"); len(parts) == 6 {
		a.endpoint = "https://modelarmor." + parts[3] + ".rep.googleapis.com/v1/" + template + ":sanitizeUserPrompt"
	}
	a.tokenFn = a.metadataToken
	return a
}

func (a *Armor) metadataToken(ctx context.Context) (string, time.Duration, error) {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet,
		"http://metadata.google.internal/computeMetadata/v1/instance/service-accounts/default/token", nil)
	req.Header.Set("Metadata-Flavor", "Google")
	resp, err := a.http.Do(req)
	if err != nil {
		return "", 0, err
	}
	defer resp.Body.Close()
	var t struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&t) != nil || t.AccessToken == "" {
		return "", 0, fmt.Errorf("metadata token: HTTP %d", resp.StatusCode)
	}
	return t.AccessToken, time.Duration(t.ExpiresIn) * time.Second, nil
}

func (a *Armor) bearer(ctx context.Context) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.token != "" && time.Now().Before(a.tokenExp) {
		return a.token, nil
	}
	tok, ttl, err := a.tokenFn(ctx)
	if err != nil {
		return "", err
	}
	a.token, a.tokenExp = tok, time.Now().Add(ttl-time.Minute)
	return tok, nil
}

// safe asks Model Armor about one text.
func (a *Armor) safe(ctx context.Context, text string) (bool, error) {
	if a.endpoint == "" {
		return false, errors.New("model armor template is not configured")
	}
	tok, err := a.bearer(ctx)
	if err != nil {
		return false, err
	}
	body, _ := json.Marshal(map[string]any{"userPromptData": map[string]string{"text": text}})
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, a.endpoint, bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/json")
	resp, err := a.http.Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return false, fmt.Errorf("model armor: HTTP %d", resp.StatusCode)
	}
	var r struct {
		SanitizationResult struct {
			FilterMatchState string `json:"filterMatchState"`
			InvocationResult string `json:"invocationResult"`
		} `json:"sanitizationResult"`
	}
	if err := json.Unmarshal(data, &r); err != nil {
		return false, err
	}
	switch r.SanitizationResult.FilterMatchState {
	case "NO_MATCH_FOUND":
		return true, nil
	case "MATCH_FOUND":
		return false, nil
	}
	return false, fmt.Errorf("model armor: unexpected result %q", r.SanitizationResult.FilterMatchState)
}

// Screen checks all texts in one call; only if that matches does it check
// each text alone, so one bad item doesn't hide the rest.
func (a *Armor) Screen(ctx context.Context, texts []string) ([]bool, error) {
	out := make([]bool, len(texts))
	if len(texts) == 0 {
		return out, nil
	}
	ok, err := a.safe(ctx, strings.Join(texts, "\n\n"))
	if err != nil {
		return nil, err
	}
	if ok {
		for i := range out {
			out[i] = true
		}
		return out, nil
	}
	var wg sync.WaitGroup
	errs := make([]error, len(texts))
	sem := make(chan struct{}, 4)
	for i, t := range texts {
		wg.Add(1)
		go func(i int, t string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			out[i], errs[i] = a.safe(ctx, t)
		}(i, t)
	}
	wg.Wait()
	for _, e := range errs {
		if e != nil {
			return nil, e
		}
	}
	return out, nil
}
