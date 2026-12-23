// Package intel fetches market context from public sources without API keys:
// EIA weekly gas storage, Open-Meteo weather (heating/cooling demand), an
// economic calendar and news headlines. Text written by outsiders (news,
// calendar titles) is screened by Model Armor before it reaches the model and
// is always marked untrusted.
package intel

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sync"
	"time"
)

type Service struct {
	http  *http.Client
	armor Screener
	log   *slog.Logger
	now   func() time.Time
	urls  urls
	mu    sync.Mutex
	cache map[string]cached
}

type urls struct {
	storage, forecast, archive, calendar, news string
}

type cached struct {
	val any
	exp time.Time
}

// Screener checks untrusted text for prompt injection and malicious links.
type Screener interface {
	// Screen returns, for each text, whether it is safe to show the model.
	Screen(ctx context.Context, texts []string) ([]bool, error)
}

func New(armor Screener, log *slog.Logger) *Service {
	return &Service{http: &http.Client{Timeout: 20 * time.Second}, armor: armor, log: log, now: time.Now,
		cache: map[string]cached{}, urls: urls{
			storage:  "https://ir.eia.gov/ngs/wngsr.json",
			forecast: "https://api.open-meteo.com/v1/forecast",
			archive:  "https://archive-api.open-meteo.com/v1/archive",
			calendar: "https://nfs.faireconomy.media/ff_calendar_thisweek.json",
			news:     "https://news.google.com/rss/search",
		}}
}

func (s *Service) get(ctx context.Context, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; TradingFloor/1.0)")
	resp, err := s.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: HTTP %d", req.URL.Host, resp.StatusCode)
	}
	return body, nil
}

// memo caches f's result under key for ttl.
func memo[T any](s *Service, key string, ttl time.Duration, f func() (T, error)) (T, error) {
	s.mu.Lock()
	if c, ok := s.cache[key]; ok && s.now().Before(c.exp) {
		s.mu.Unlock()
		return c.val.(T), nil
	}
	s.mu.Unlock()
	v, err := f()
	if err != nil {
		return v, err
	}
	s.mu.Lock()
	s.cache[key] = cached{val: v, exp: s.now().Add(ttl)}
	s.mu.Unlock()
	return v, nil
}
