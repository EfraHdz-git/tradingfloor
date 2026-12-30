package analysis

import (
	"math"
	"testing"
)

func TestSMAAndStdDev(t *testing.T) {
	x := []float64{1, 2, 3, 4, 5}
	s := SMA(x, 3)
	if !math.IsNaN(s[1]) || s[2] != 2 || s[4] != 4 {
		t.Fatalf("sma %v", s)
	}
	d := StdDev([]float64{2, 4, 4, 4, 5, 5, 7, 9}, 8)
	if math.Abs(d[7]-2) > 1e-9 {
		t.Fatalf("stddev %v", d)
	}
	if v := SMA(x, 9); !math.IsNaN(v[4]) {
		t.Fatal("short input: NaN")
	}
}
