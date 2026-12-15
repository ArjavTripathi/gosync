package readsim

import (
	"testing"
	"time"
)

func byName(rs []Result) map[string]Result {
	m := map[string]Result{}
	for _, r := range rs {
		m[r.Strategy] = r
	}
	return m
}

func TestIdealConditionsAreAlwaysCorrect(t *testing.T) {
	cfg := Config{Trials: 50, Sessions: 100, Devices: 3, Offline: 0, Back: 0, QuickSwitch: 0.5, Skew: 0, Seed: 7}
	for _, r := range Run(cfg) {
		if r.WrongOpens != 0 || r.LostUpdates != 0 || r.Prompts != 0 {
			t.Errorf("%s: %+v", r.Strategy, r)
		}
	}
}

func TestDeterministic(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Trials = 20
	a, b := Run(cfg), Run(cfg)
	for i := range a {
		if a[i] != b[i] {
			t.Fatalf("same seed gave different results: %+v vs %+v", a[i], b[i])
		}
	}
}

func TestSkewHurtsPhysicalClocksNotHLC(t *testing.T) {
	cfg := Config{Trials: 100, Sessions: 150, Devices: 3, Offline: 0, Back: 0, QuickSwitch: 0.6, Skew: time.Hour, Seed: 3}
	m := byName(Run(cfg))
	phys, causal := m["LWW, physical clocks"], m["LWW, HLC + causal base"]
	if phys.WrongOpens == 0 {
		t.Fatal("expected skewed physical clocks to cause wrong opens")
	}
	if causal.WrongOpens != 0 || causal.LostUpdates != 0 {
		t.Fatalf("causal ordering should be immune to skew when everyone is online: %+v", causal)
	}
	if m["LWW, HLC"].WrongOpens != 0 {
		t.Fatalf("HLC should order online writes despite skew: %+v", m["LWW, HLC"])
	}
}

func TestFurthestPageBreaksRereading(t *testing.T) {
	cfg := Config{Trials: 50, Sessions: 100, Devices: 3, Offline: 0.3, Back: 0.3, QuickSwitch: 0.3, Skew: 0, Seed: 5}
	m := byName(Run(cfg))
	if m["Furthest page wins"].WrongOpens <= m["Prompt on conflict"].WrongOpens {
		t.Fatalf("furthest-page should mislead re-readers more than prompting: %+v vs %+v", m["Furthest page wins"], m["Prompt on conflict"])
	}
	if m["Prompt on conflict"].LostUpdates != 0 {
		t.Fatalf("prompting should never lose the latest position: %+v", m["Prompt on conflict"])
	}
}
