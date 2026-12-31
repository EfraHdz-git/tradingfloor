package auto

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

// The owner's default size per market, set from the Settings page with the
// passkey (2026-12-31). In rule-only trading these are the exact sizes used;
// ChatGPT's orders default to them too.

// SizesAction is the passkey approval that changes the sizes.
const SizesAction = "autopilot_sizes"

// RequestSizes asks for the passkey to set sizes (each above 0). Each size is checked against Capital.com's minimum and
// step for that market when the broker can be reached.
func (e *Engine) RequestSizes(ctx context.Context, uid string, sizes map[string]float64) (string, error) {
	if e.Approve == nil {
		return "", errors.New("approvals are not available")
	}
	pol, err := loadPolicy(ctx, e.Store, uid)
	if err != nil {
		return "", err
	}
	clean := map[string]float64{}
	var lines []string
	for epic, sz := range sizes {
		epic = strings.ToUpper(strings.TrimSpace(epic))
		if epic == "" || math.IsNaN(sz) || sz <= 0 {
			return "", fmt.Errorf("size for %q must be more than 0", epic)
		}
		if old := pol.InstrumentSizes[epic]; old == sz {
			continue
		}
		clean[epic] = sz
	}
	if len(clean) == 0 {
		return "", errors.New("nothing changes")
	}
	if e.Brokers != nil {
		if b, err := e.Brokers.For(ctx, uid); err == nil && b != nil {
			for epic, sz := range clean {
				m, err := b.Market(ctx, epic)
				if err != nil {
					continue
				}
				if m.MinDealSize > 0 && sz < m.MinDealSize {
					return "", fmt.Errorf("%s: Capital.com's smallest size is %g", epic, m.MinDealSize)
				}
				if m.MaxDealSize > 0 && sz > m.MaxDealSize {
					return "", fmt.Errorf("%s: Capital.com's largest size is %g", epic, m.MaxDealSize)
				}
				if inc := m.MinSizeIncrement; inc > 0 {
					if steps := sz / inc; math.Abs(steps-math.Round(steps)) > 1e-6 {
						return "", fmt.Errorf("%s: sizes go in steps of %g", epic, inc)
					}
				}
			}
		}
	}
	for epic, sz := range clean {
		lines = append(lines, fmt.Sprintf("%s: %s -> %s", epic, sizeText(pol.InstrumentSizes[epic]), sizeText(sz)))
	}
	sort.Strings(lines)
	var warn []string
	for epic, sz := range clean {
		if old := pol.InstrumentSizes[epic]; old > 0 && sz >= 2*old {
			warn = append(warn, fmt.Sprintf("%s more than doubles (%g -> %g).", epic, old, sz))
		}
	}
	sort.Strings(warn)
	p, err := e.Approve.RequestAction(ctx, uid, SizesAction, "Change the default sizes", lines, warn, clean)
	if err != nil {
		return "", err
	}
	return p.ApprovalURL, nil
}

func sizeText(v float64) string {
	if v == 0 {
		return "none"
	}
	return fmt.Sprintf("%g", v)
}

// ApproveSizes stores the sizes (after the passkey).
func (e *Engine) ApproveSizes(ctx context.Context, uid string, data json.RawMessage) (string, error) {
	var in map[string]float64
	if err := json.Unmarshal(data, &in); err != nil {
		return "", err
	}
	pol, err := loadPolicy(ctx, e.Store, uid)
	if err != nil {
		return "", err
	}
	if pol.InstrumentSizes == nil {
		pol.InstrumentSizes = map[string]float64{}
	}
	var lines []string
	for epic, sz := range in {
		if sz <= 0 {
			continue
		}
		lines = append(lines, fmt.Sprintf("%s %s", epic, sizeText(sz)))
		pol.InstrumentSizes[epic] = sz
	}
	if err := pol.Validate(); err != nil {
		return "", err
	}
	if err := e.Store.PutSetting(ctx, uid, "autopilot_policy", pol); err != nil {
		return "", err
	}
	sort.Strings(lines)
	_ = e.Store.Audit(ctx, uid, "user:"+uid, "autopilot.sizes", in)
	msg := "Sizes updated: " + strings.Join(lines, ", ")
	e.publish(ctx, uid, "autopilot_policy", "Default sizes updated", msg, "")
	return msg, nil
}
