package auto

import (
	"math"
	"regexp"
	"strconv"
	"strings"
)

// Grounding is a deterministic hallucination check: every price-like number
// an agent cites in its thesis, invalidation or evidence must appear in the
// snapshot it was given (within 0.05%, which allows a rounded level).
// Proposed entry, stop and target levels are not claims and are not checked.
type Grounding struct {
	PriceClaims int       `json:"price_claims"`
	Unverified  int       `json:"unverified"`
	Values      []float64 `json:"unverified_values,omitempty"`
}

var numberRe = regexp.MustCompile(`-?\d+(?:[.,]\d+)?`)

func numbers(s string) []float64 {
	var out []float64
	for _, m := range numberRe.FindAllString(s, -1) {
		if v, err := strconv.ParseFloat(strings.ReplaceAll(m, ",", ""), 64); err == nil {
			out = append(out, v)
		}
	}
	return out
}

func grounding(d discovery, snapshot string, price float64) Grounding {
	var g Grounding
	if price <= 0 {
		return g
	}
	known := numbers(snapshot)
	text := d.Thesis + " " + d.Invalidation + " " + strings.Join(d.Evidence, " ")
	for _, v := range numbers(text) {
		if v < price*0.5 || v > price*1.5 {
			continue // not a price (RSI, %, hours…)
		}
		g.PriceClaims++
		found := false
		for _, k := range known {
			if math.Abs(k-v) <= math.Abs(v)*0.0005 {
				found = true
				break
			}
		}
		if !found {
			g.Unverified++
			if len(g.Values) < 10 {
				g.Values = append(g.Values, v)
			}
		}
	}
	return g
}
