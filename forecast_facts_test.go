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

	// Регрессии ревью: без аспектов Луны и без дублей событий у знака.
	for _, f := range got.General.Events {
		if f.Type == "aspect" && len(f.Planets) == 2 && (f.Planets[0] == "1" || f.Planets[1] == "1") {
			t.Fatalf("аспект Луны в общих фактах: %+v", f)
		}
	}
	for m, mu := range got.Months {
		for _, f := range mu.Events {
			if f.Type == "aspect" && len(f.Planets) == 2 && (f.Planets[0] == "1" || f.Planets[1] == "1") {
				t.Fatalf("аспект Луны в фактах месяца %s: %+v", m, f)
			}
		}
	}
	seen := map[string]bool{}
	for _, f := range sg.Year.Events {
		if seen[f.ID] {
			t.Fatalf("дубль события в знаковых фактах: %s", f.ID)
		}
		seen[f.ID] = true
	}
	cfgWithSigns, cfgWithSign := 0, 0
	minorEarly, minorLate := false, false
	for _, iv := range got.General.Configurations {
		if iv.Peak == "" {
			t.Fatalf("у конфигурации нет пика: %+v", iv)
		}
		if len(iv.Signs) == len(iv.Planets) && len(iv.Signs) > 0 {
			cfgWithSigns++
		}
		if iv.Sign != nil {
			cfgWithSign++
		}
		if iv.Type == forecastConfigTypeMinorTrine && iv.Apex == "Neptune" && len(iv.Planets) == 3 {
			if iv.From < "2027-01-01" {
				minorEarly = true
			}
			if iv.To > "2028-01-01" {
				minorLate = true
			}
		}
	}
	if !minorEarly || !minorLate {
		t.Fatalf("малый тригон Уран–Нептун–Плутон не выходит за границы 2027: early=%v late=%v", minorEarly, minorLate)
	}
	if cfgWithSigns == 0 || cfgWithSign == 0 {
		t.Fatalf("у конфигураций не заполнены знаки: signs=%d sign=%d", cfgWithSigns, cfgWithSign)
	}
	hasMystic, hasNamed := false, false
	for _, iv := range got.General.Configurations {
		if iv.Type == forecastConfigTypeMysticRectangle && iv.MoonTriggered {
			hasMystic = true
		}
	}
	for _, na := range got.General.NamedAspects {
		if len(na.Pair) == 2 && na.Pair[0] == "Jupiter" && na.Pair[1] == "Saturn" &&
			na.Aspect == "trine" && na.MoonTriggered && na.Peak != "" {
			hasNamed = true
		}
	}
	if !hasMystic || !hasNamed {
		t.Fatalf("нет конфигураций/именных аспектов 2027: mystic=%v named=%v", hasMystic, hasNamed)
	}
	if len(sg.Year.Emphasis) == 0 {
		t.Fatal("у знака нет акцентов домов")
	}
	if len(got.General.Emphasis) != 0 {
		t.Fatal("у общего прогноза не должно быть домов-акцентов")
	}
}
