package rules

import (
	"testing"
	"time"
)

var lagos = time.FixedZone("WAT", 3600)

func at(day time.Weekday, hh, mm int) time.Time {
	base := time.Date(2026, 12, 6, hh, mm, 0, 0, lagos)
	return base.AddDate(0, 0, int(day)-int(base.Weekday()))
}

func policy() Policy {
	return Policy{
		Capacity:       map[Source]float64{Grid: 5000, Generator: 3000, Inverter: 2500},
		ShedAt:         0.9,
		RestoreAt:      0.75,
		RestoreHold:    2 * time.Minute,
		SOCShedHeavy:   60,
		SOCShedComfort: 35,
		SOCHysteresis:  5,
		NoHeavyOn:      []Source{Generator},
	}
}

func house() []Load {
	return []Load{
		{ID: "fridge", Priority: Essential, RatedW: 150},
		{ID: "lights", Priority: Essential, RatedW: 120},
		{ID: "tv", Priority: Comfort, RatedW: 200},
		{ID: "ac", Priority: Heavy, RatedW: 1800},
		{ID: "heater", Priority: Heavy, RatedW: 1500},
	}
}

func allOn(power map[string]float64) map[string]LoadState {
	s := map[string]LoadState{}
	for id, w := range power {
		s[id] = LoadState{PowerW: w, Relay: true, Online: true}
	}
	return s
}

func TestParseClock(t *testing.T) {
	cases := map[string]int{"00:00": 0, "06:30": 390, "24:00": 1440}
	for in, want := range cases {
		got, ok := ParseClock(in)
		if !ok || got != want {
			t.Fatalf("%s: got %d %v", in, got, ok)
		}
	}
	for _, bad := range []string{"", "7", "25:00", "12:60", "24:01", "a:b"} {
		if _, ok := ParseClock(bad); ok {
			t.Fatalf("%q should fail", bad)
		}
	}
}

func TestWindowOvernight(t *testing.T) {
	w := Window{On: 22 * 60, Off: 6 * 60, Days: []time.Weekday{time.Friday}}
	if !w.Contains(at(time.Friday, 23, 0)) {
		t.Fatal("friday 23:00 should be inside")
	}
	if !w.Contains(at(time.Saturday, 5, 59)) {
		t.Fatal("saturday 05:59 belongs to friday's window")
	}
	if w.Contains(at(time.Saturday, 23, 0)) {
		t.Fatal("saturday night is not scheduled")
	}
	if w.Contains(at(time.Friday, 5, 0)) {
		t.Fatal("friday early morning belongs to thursday")
	}
}

func TestScheduleAndOverride(t *testing.T) {
	loads := []Load{{ID: "pump", Priority: Heavy, RatedW: 750, Schedule: []Window{{On: 6 * 60, Off: 7 * 60}}}}
	site := Site{Source: Grid}
	now := at(time.Monday, 6, 15)
	d := Evaluate(now, site, loads, map[string]LoadState{}, policy())
	if !d["pump"].On || d["pump"].Reason != ReasonSchedule {
		t.Fatalf("pump should run in window: %+v", d["pump"])
	}
	d = Evaluate(at(time.Monday, 8, 0), site, loads, map[string]LoadState{}, policy())
	if d["pump"].On || d["pump"].Reason != ReasonOffWindow {
		t.Fatalf("pump should be off outside window: %+v", d["pump"])
	}
	st := map[string]LoadState{"pump": {Override: &Override{On: true, Until: at(time.Monday, 9, 0)}}}
	d = Evaluate(at(time.Monday, 8, 0), site, loads, st, policy())
	if !d["pump"].On || d["pump"].Reason != ReasonOverride {
		t.Fatalf("override should win: %+v", d["pump"])
	}
	d = Evaluate(at(time.Monday, 9, 1), site, loads, st, policy())
	if d["pump"].On {
		t.Fatal("expired override must not apply")
	}
}

func TestGeneratorBlocksHeavy(t *testing.T) {
	d := Evaluate(at(time.Monday, 12, 0), Site{Source: Generator}, house(), allOn(map[string]float64{"fridge": 120, "lights": 80}), policy())
	for _, id := range []string{"ac", "heater"} {
		if d[id].On || d[id].Reason != ShedSource {
			t.Fatalf("%s should be blocked on generator: %+v", id, d[id])
		}
	}
	if !d["tv"].On || !d["fridge"].On {
		t.Fatal("comfort and essential loads stay on generator")
	}
}

func TestBatteryThresholdsWithHysteresis(t *testing.T) {
	p := policy()
	site := Site{Source: Inverter, SOC: 50, HasSOC: true}
	d := Evaluate(at(time.Monday, 21, 0), site, house(), map[string]LoadState{}, p)
	if d["ac"].On || d["ac"].Reason != ShedBattery {
		t.Fatalf("heavy should shed below 60%%: %+v", d["ac"])
	}
	if !d["tv"].On {
		t.Fatal("comfort stays above 35%")
	}
	site.SOC = 30
	d = Evaluate(at(time.Monday, 21, 0), site, house(), map[string]LoadState{}, p)
	if d["tv"].On || !d["fridge"].On || !d["lights"].On {
		t.Fatalf("only essentials survive at 30%%: %+v", d)
	}
	site.SOC = 37
	shed := map[string]LoadState{"tv": {Shed: true, ShedWhy: ShedBattery}}
	d = Evaluate(at(time.Monday, 21, 0), site, house(), shed, p)
	if d["tv"].On {
		t.Fatal("tv must wait for 40% before returning")
	}
	site.SOC = 41
	d = Evaluate(at(time.Monday, 21, 0), site, house(), shed, p)
	if !d["tv"].On {
		t.Fatal("tv returns above hysteresis band")
	}
}

func TestOverrideBeatsBatteryButNotEssentialRule(t *testing.T) {
	site := Site{Source: Inverter, SOC: 20, HasSOC: true}
	now := at(time.Monday, 21, 0)
	st := map[string]LoadState{"tv": {Override: &Override{On: true, Until: now.Add(time.Hour)}}}
	d := Evaluate(now, site, house(), st, policy())
	if !d["tv"].On || d["tv"].Reason != ReasonOverride {
		t.Fatalf("manual override keeps the tv on: %+v", d["tv"])
	}
}

func TestOverloadShedsHeaviestLowestPriorityFirst(t *testing.T) {
	st := allOn(map[string]float64{"fridge": 150, "lights": 100, "tv": 180, "ac": 1700, "heater": 1450})
	d := Evaluate(at(time.Monday, 14, 0), Site{Source: Inverter}, house(), st, policy())
	if d["ac"].On || d["ac"].Reason != ShedOverload {
		t.Fatalf("ac is the biggest heavy load: %+v", d["ac"])
	}
	if !d["heater"].On {
		t.Fatal("dropping the ac alone brings 3580W under 90% of 2500W")
	}
	if !d["tv"].On || !d["fridge"].On {
		t.Fatal("shedding should stop once under the limit")
	}
}

func TestOverloadNeverShedsEssential(t *testing.T) {
	st := allOn(map[string]float64{"fridge": 1500, "lights": 1400})
	d := Evaluate(at(time.Monday, 14, 0), Site{Source: Inverter}, house(), st, policy())
	if !d["fridge"].On || !d["lights"].On {
		t.Fatal("essential loads are never shed")
	}
}

func TestOverloadRestoreWaitsForHoldAndHeadroom(t *testing.T) {
	now := at(time.Monday, 14, 0)
	st := allOn(map[string]float64{"fridge": 150, "lights": 100})
	st["ac"] = LoadState{Shed: true, ShedWhy: ShedOverload, ShedSince: now.Add(-30 * time.Second), Online: true}
	d := Evaluate(now, Site{Source: Grid}, house(), st, policy())
	if d["ac"].On {
		t.Fatal("restore must wait for the hold time")
	}
	st["ac"] = LoadState{Shed: true, ShedWhy: ShedOverload, ShedSince: now.Add(-5 * time.Minute), Online: true}
	d = Evaluate(now, Site{Source: Grid}, house(), st, policy())
	if !d["ac"].On {
		t.Fatalf("ac fits in 5kW grid headroom: %+v", d["ac"])
	}
	d = Evaluate(now, Site{Source: Inverter}, house(), st, policy())
	if d["ac"].On {
		t.Fatal("1800W does not fit under 75% of a 2500W inverter with 250W running")
	}
}

func TestOneRestorePerHeadroom(t *testing.T) {
	now := at(time.Monday, 14, 0)
	old := now.Add(-10 * time.Minute)
	st := allOn(map[string]float64{"fridge": 150, "lights": 650})
	st["ac"] = LoadState{Shed: true, ShedWhy: ShedOverload, ShedSince: old}
	st["heater"] = LoadState{Shed: true, ShedWhy: ShedOverload, ShedSince: old}
	d := Evaluate(now, Site{Source: Grid}, house(), st, policy())
	if d["ac"].On && d["heater"].On {
		t.Fatal("3300W of restores on top of 800W would cross 75% of 5kW")
	}
	if !d["ac"].On && !d["heater"].On {
		t.Fatal("one of them fits")
	}
}
