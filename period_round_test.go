package main

import (
	"math"
	"testing"

	"github.com/damirmur/swisseph_build/pkg/astro"
)

func TestRoundPeriodDataToFourDecimals(t *testing.T) {
	in := astro.PeriodData{
		Date: []string{"2026-01-01T00:00:00Z"},
		Planets: map[string][]float64{
			"0": {280.10799794639365, -0.00001, 359.99996},
		},
		Speed: map[string][]float64{
			"0": {1.01924246236987, 0, -0.00004},
		},
	}
	roundPeriodData(&in)
	wantPlanets := []float64{280.108, 0, 0}
	wantSpeed := []float64{1.0192, 0, 0}
	for i, want := range wantPlanets {
		if got := in.Planets["0"][i]; math.Abs(got-want) > 1e-9 {
			t.Errorf("планета[%d] = %v, ожидалось %v", i, got, want)
		}
	}
	for i, want := range wantSpeed {
		if got := in.Speed["0"][i]; math.Abs(got-want) > 1e-9 {
			t.Errorf("скорость[%d] = %v, ожидалось %v", i, got, want)
		}
	}
}
