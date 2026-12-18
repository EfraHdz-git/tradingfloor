package intel

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"time"
)

type Region struct {
	Name           string  `json:"name"`
	Bcf            float64 `json:"bcf"`
	WeekChange     float64 `json:"week_change_bcf"`
	YearAgoBcf     float64 `json:"year_ago_bcf"`
	VsYearAgoPct   float64 `json:"vs_year_ago_pct"`
	FiveYrAvgBcf   float64 `json:"five_year_avg_bcf"`
	VsFiveYrAvgPct float64 `json:"vs_five_year_avg_pct"`
}

type Storage struct {
	Source      string   `json:"source"`
	ReleaseDate string   `json:"release_date"`
	WeekEnding  string   `json:"week_ending"`
	Lower48     Region   `json:"lower_48"`
	Regions     []Region `json:"regions"`
	Note        string   `json:"note"`
}

// GasStorage returns the latest EIA Weekly Natural Gas Storage Report.
func (s *Service) GasStorage(ctx context.Context) (*Storage, error) {
	return memo(s, "storage", 30*time.Minute, func() (*Storage, error) {
		body, err := s.get(ctx, s.urls.storage)
		if err != nil {
			return nil, err
		}
		body = bytes.TrimPrefix(body, []byte("\xef\xbb\xbf"))
		var r struct {
			ReleaseDate string `json:"release_date"`
			CurrentWeek string `json:"current_week"`
			Series      []struct {
				Name       string `json:"name"`
				Calculated struct {
					FiveYr    float64 `json:"5yr-avg"`
					NetChange float64 `json:"net_change"`
					PctYr     float64 `json:"pct-change_yrago"`
					Pct5      float64 `json:"pct-chg_5yr-avg"`
				} `json:"calculated"`
				Data [][2]any `json:"data"`
			} `json:"series"`
		}
		if err := json.Unmarshal(body, &r); err != nil {
			return nil, fmt.Errorf("EIA storage: %w", err)
		}
		out := &Storage{Source: "EIA Weekly Natural Gas Storage Report (ir.eia.gov)", ReleaseDate: r.ReleaseDate,
			WeekEnding: r.CurrentWeek,
			Note: "Released Thursdays 10:30 ET. A smaller draw (or bigger injection) than the market expected is usually " +
				"bearish for price, and the reverse bullish; the expectation itself is not in this report."}
		for _, se := range r.Series {
			reg := Region{Name: se.Name, WeekChange: se.Calculated.NetChange, FiveYrAvgBcf: se.Calculated.FiveYr,
				VsYearAgoPct: se.Calculated.PctYr, VsFiveYrAvgPct: se.Calculated.Pct5}
			for i, d := range se.Data {
				v, _ := d[1].(float64)
				switch i {
				case 0:
					reg.Bcf = v
				case 2:
					reg.YearAgoBcf = v
				}
			}
			if se.Name == "total lower 48 states" {
				out.Lower48 = reg
			} else {
				out.Regions = append(out.Regions, reg)
			}
		}
		if out.Lower48.Bcf == 0 {
			return nil, fmt.Errorf("EIA storage: no lower 48 total in the report")
		}
		return out, nil
	})
}
