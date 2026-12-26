package main

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/damirmur/swisseph_build/pkg/astro"
)

func TestForecastComputeFactsSmoke(t *testing.T) {
	if ephe := GetEphePath(); ephe == "" {
		t.Skip("нет каталога эфемерид")
	}
	t.Setenv("FORECAST_STORE_DIR", t.TempDir())
	calc := astro.NewCalculator(GetEphePath())
	defer calc.Close()
	start := time.Now()
	facts, signs, err := forecastComputeFacts(context.Background(), calc, 2027)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("готово за %s", time.Since(start))
	fb, _ := json.Marshal(facts)
	t.Logf("facts=%d КБ events=%d configs=%d signs=%d", len(fb)/1024, len(facts.General.Events), len(facts.General.Configurations), len(signs.Signs))
	if len(facts.General.Events) == 0 || len(facts.General.Configurations) == 0 || len(signs.Signs) != 12 {
		t.Fatalf("пустые факты")
	}
	if err := forecastWriteFacts(facts, signs); err != nil {
		t.Fatal(err)
	}
	var total int
	for s := 0; s < 12; s++ {
		b, err := os.ReadFile(forecastSignPath(2027, s))
		if err != nil {
			t.Fatalf("знак %d: %v", s, err)
		}
		total += len(b)
	}
	t.Logf("знаки суммарно %d КБ", total/1024)
	got, err := forecastLoadFacts(2027)
	if err != nil {
		t.Fatal(err)
	}
	if got.Year != 2027 || got.Version != forecastFactsVersion {
		t.Fatalf("не совпало: %+v", got)
	}
	sg, err := forecastLoadSign(2027, 0)
	if err != nil {
		t.Fatal(err)
	}
	// Проверим, что для знака 0 (Овен) дома посчитаны от Овна:
	// eclipse 2027-02-06? просто убедимся, что у фактов есть дома 1..12.
	hasHouse := false
	for _, f := range sg.Year.Events {
		for _, h := range f.Houses {
			if h >= 1 && h <= 12 {
				hasHouse = true
			}
		}
	}
	if !hasHouse {
		t.Fatal("у знаковых фактов нет домов")
	}
}
