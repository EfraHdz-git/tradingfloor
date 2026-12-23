package intel

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"strings"
	"time"
)

// Cities are the gas-demand cities used in TradingFloor's research.
var Cities = []struct {
	Name     string
	Lat, Lon float64
}{
	{"New York", 40.71, -74.01}, {"Chicago", 41.88, -87.63}, {"Boston", 42.36, -71.06},
	{"Philadelphia", 39.95, -75.17}, {"Detroit", 42.33, -83.05}, {"Atlanta", 33.75, -84.39},
	{"Houston", 29.76, -95.37}, {"Dallas", 32.78, -96.80},
}

type DemandDay struct {
	Date      string  `json:"date"`
	HDD       float64 `json:"hdd"`
	CDD       float64 `json:"cdd"`
	NormalHDD float64 `json:"normal_hdd"`
	NormalCDD float64 `json:"normal_cdd"`
	LastYrHDD float64 `json:"last_year_hdd"`
	LastYrCDD float64 `json:"last_year_cdd"`
}

type DemandWindow struct {
	Days          string  `json:"days"`
	DegreeDays    float64 `json:"degree_days"`
	Normal        float64 `json:"normal"`
	VsNormalPct   float64 `json:"vs_normal_pct"`
	LastYear      float64 `json:"last_year"`
	VsLastYearPct float64 `json:"vs_last_year_pct"`
}

type Weather struct {
	Source   string       `json:"source"`
	Cities   []string     `json:"cities"`
	Measure  string       `json:"measure"`
	Next7    DemandWindow `json:"days_1_7"`
	Days8_14 DemandWindow `json:"days_8_14"`
	Daily    []DemandDay  `json:"daily"`
	Note     string       `json:"note"`
}

func degreeDays(meanC float64) (hdd, cdd float64) {
	f := meanC*9/5 + 32
	return math.Max(0, 65-f), math.Max(0, f-65)
}

// temps fetches daily mean temperatures for all cities in one request:
// result[city][date] = °C. Open-Meteo returns an array for several locations.
func (s *Service) temps(ctx context.Context, base string, extra url.Values) ([]map[string]float64, error) {
	var lats, lons []string
	for _, c := range Cities {
		lats = append(lats, fmt.Sprint(c.Lat))
		lons = append(lons, fmt.Sprint(c.Lon))
	}
	q := url.Values{"latitude": {strings.Join(lats, ",")}, "longitude": {strings.Join(lons, ",")},
		"daily": {"temperature_2m_mean"}, "timezone": {"UTC"}}
	for k, v := range extra {
		q[k] = v
	}
	body, err := s.get(ctx, base+"?"+q.Encode())
	if err != nil {
		return nil, err
	}
	var locs []struct {
		Daily struct {
			Time []string   `json:"time"`
			T    []*float64 `json:"temperature_2m_mean"`
		} `json:"daily"`
	}
	if err := json.Unmarshal(body, &locs); err != nil {
		return nil, err
	}
	if len(locs) != len(Cities) {
		return nil, fmt.Errorf("expected %d locations, got %d", len(Cities), len(locs))
	}
	out := make([]map[string]float64, len(locs))
	for i, l := range locs {
		out[i] = map[string]float64{}
		for j, d := range l.Daily.Time {
			if j < len(l.Daily.T) && l.Daily.T[j] != nil {
				out[i][d] = *l.Daily.T[j]
			}
		}
	}
	return out, nil
}

// history returns the same 14 calendar days in each of the last 10 years
// (one small request per year, cached for a day).
func (s *Service) history(ctx context.Context, start time.Time) ([]map[string]float64, error) {
	return memo(s, "weather-history:"+start.Format("2006-01-02"), 24*time.Hour, func() ([]map[string]float64, error) {
		merged := make([]map[string]float64, len(Cities))
		for i := range merged {
			merged[i] = map[string]float64{}
		}
		for y := 1; y <= 10; y++ {
			from := start.AddDate(-y, 0, 0)
			part, err := s.temps(ctx, s.urls.archive, url.Values{"start_date": {from.Format("2006-01-02")},
				"end_date": {from.AddDate(0, 0, 13).Format("2006-01-02")}})
			if err != nil {
				return nil, err
			}
			for i := range part {
				for d, t := range part[i] {
					merged[i][d] = t
				}
			}
		}
		return merged, nil
	})
}

// WeatherDemand compares the 14-day forecast heating and cooling degree days
// with the last 10 years and with last year (cities equally weighted).
func (s *Service) WeatherDemand(ctx context.Context) (*Weather, error) {
	return memo(s, "weather", time.Hour, func() (*Weather, error) {
		start := s.now().UTC().Truncate(24 * time.Hour)
		forecast, err := s.temps(ctx, s.urls.forecast, url.Values{"forecast_days": {"14"}})
		if err != nil {
			return nil, fmt.Errorf("weather forecast: %w", err)
		}
		hist, err := s.history(ctx, start)
		if err != nil {
			return nil, fmt.Errorf("weather history: %w", err)
		}
		out := &Weather{Source: "Open-Meteo forecast and ERA5 archive",
			Measure: "Equal-weight average across the cities of daily degree days (°F, base 65°F): HDD = heating demand, CDD = cooling demand.",
			Note: "More heating degree days than normal in winter (or cooling degree days in summer) means more gas burned: " +
				"usually supportive for price; milder than normal is usually bearish. Forecasts beyond a week change often."}
		for _, c := range Cities {
			out.Cities = append(out.Cities, c.Name)
		}
		n := float64(len(Cities))
		for d := 0; d < 14; d++ {
			day := start.AddDate(0, 0, d)
			key := day.Format("2006-01-02")
			dd := DemandDay{Date: key}
			ok := true
			for ci := range Cities {
				t, has := forecast[ci][key]
				if !has {
					ok = false
					break
				}
				h, c := degreeDays(t)
				dd.HDD += h / n
				dd.CDD += c / n
				var nh, nc float64
				years := 0
				for y := 1; y <= 10; y++ {
					if past, has := hist[ci][day.AddDate(-y, 0, 0).Format("2006-01-02")]; has {
						ph, pc := degreeDays(past)
						nh += ph
						nc += pc
						years++
						if y == 1 {
							dd.LastYrHDD += ph / n
							dd.LastYrCDD += pc / n
						}
					}
				}
				if years > 0 {
					dd.NormalHDD += nh / float64(years) / n
					dd.NormalCDD += nc / float64(years) / n
				}
			}
			if !ok {
				break
			}
			out.Daily = append(out.Daily, dd)
		}
		if len(out.Daily) == 0 {
			return nil, fmt.Errorf("weather: no forecast days")
		}
		out.Next7 = window(out.Daily, 0, 7, "1-7")
		out.Days8_14 = window(out.Daily, 7, 14, "8-14")
		for i := range out.Daily {
			d := &out.Daily[i]
			d.HDD, d.CDD, d.NormalHDD, d.NormalCDD = r1(d.HDD), r1(d.CDD), r1(d.NormalHDD), r1(d.NormalCDD)
			d.LastYrHDD, d.LastYrCDD = r1(d.LastYrHDD), r1(d.LastYrCDD)
		}
		return out, nil
	})
}

func r1(x float64) float64 { return math.Round(x*10) / 10 }

func window(days []DemandDay, from, to int, label string) DemandWindow {
	w := DemandWindow{Days: label}
	if from >= len(days) {
		return w
	}
	if to > len(days) {
		to = len(days)
	}
	for _, d := range days[from:to] {
		w.DegreeDays += d.HDD + d.CDD
		w.Normal += d.NormalHDD + d.NormalCDD
		w.LastYear += d.LastYrHDD + d.LastYrCDD
	}
	if w.Normal > 0 {
		w.VsNormalPct = r1((w.DegreeDays/w.Normal - 1) * 100)
	}
	if w.LastYear > 0 {
		w.VsLastYearPct = r1((w.DegreeDays/w.LastYear - 1) * 100)
	}
	w.DegreeDays, w.Normal, w.LastYear = r1(w.DegreeDays), r1(w.Normal), r1(w.LastYear)
	return w
}
