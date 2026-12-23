package store

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// ExportTables are the tables copied to the analytics warehouse, with the
// column that marks a new or changed row. They hold no credentials.
var ExportTables = map[string]string{
	"agent_decisions": "created_at",
	"rounds":          "updated_at",
	"proposals":       "updated_at",
	"executions":      "updated_at",
	"human_trades":    "updated_at",
	"risk_checks":     "created_at",
	"reviews":         "created_at",
	"evaluations":     "created_at",
	"security_events": "created_at",
	"candidates":      "updated_at",
}

// JSONColumns hold JSON text, per table.
var JSONColumns = map[string]map[string]bool{
	"agent_decisions": {"output": true},
	"rounds":          {"labels": true, "committee": true},
	"proposals":       {"detail": true},
	"executions":      {"request": true},
	"human_trades":    {"compliance": true, "events": true, "notes": true},
	"risk_checks":     {"verdict": true, "overrides": true},
	"reviews":         {"output": true},
	"evaluations":     {"scores": true},
	"security_events": {"filters": true},
	"candidates":      {"history": true},
}

// Column describes one exported column.
type Column struct {
	Name string
	Kind string // INT, FLOAT, TEXT, TIME (unix seconds), JSON
}

// timeColumn: integer unix-seconds columns.
func timeColumn(name string) bool {
	return strings.HasSuffix(name, "_at") || name == "hold_until" || name == "checked_until"
}

// ExportRows returns rows of table changed at or after since (unix seconds),
// oldest first, with each column's kind, and the newest change time seen.
func (s *Store) ExportRows(ctx context.Context, table string, since int64, limit int) ([]Column, []map[string]any, int64, error) {
	mark, ok := ExportTables[table]
	if !ok {
		return nil, nil, 0, fmt.Errorf("table %q is not exported", table)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT * FROM `+table+` WHERE `+mark+` >= ? ORDER BY `+mark+` LIMIT ?`, since, limit)
	if err != nil {
		return nil, nil, 0, err
	}
	defer rows.Close()
	types, err := rows.ColumnTypes()
	if err != nil {
		return nil, nil, 0, err
	}
	cols := make([]Column, len(types))
	for i, t := range types {
		c := Column{Name: t.Name()}
		dt := strings.ToUpper(t.DatabaseTypeName())
		switch {
		case JSONColumns[table][c.Name]:
			c.Kind = "JSON"
		case timeColumn(c.Name):
			c.Kind = "TIME"
		case strings.Contains(dt, "INT"):
			c.Kind = "INT"
		case strings.Contains(dt, "REAL") || strings.Contains(dt, "FLOA") || strings.Contains(dt, "DOUB") || strings.Contains(dt, "NUMERIC"):
			c.Kind = "FLOAT"
		default:
			c.Kind = "TEXT"
		}
		cols[i] = c
	}
	var out []map[string]any
	var newest int64
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, nil, 0, err
		}
		m := map[string]any{}
		for i, c := range cols {
			v := vals[i]
			if b, ok := v.([]byte); ok {
				v = string(b)
			}
			if v == nil {
				continue
			}
			if c.Kind == "JSON" {
				if str, ok := v.(string); ok && str == "" {
					continue // empty is not JSON
				}
			}
			switch c.Kind {
			case "TIME":
				n := toInt(v)
				if c.Name == mark && n > newest {
					newest = n
				}
				if n == 0 {
					continue
				}
				v = time.Unix(n, 0).UTC().Format(time.RFC3339)
			case "INT":
				v = toInt(v)
			}
			m[c.Name] = v
		}
		out = append(out, m)
	}
	return cols, out, newest, rows.Err()
}

func toInt(v any) int64 {
	switch x := v.(type) {
	case int64:
		return x
	case int:
		return int64(x)
	case float64:
		return int64(x)
	case bool:
		if x {
			return 1
		}
	}
	return 0
}
