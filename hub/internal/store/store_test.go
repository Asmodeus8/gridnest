package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func open(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "g.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestEnergyPerLagosDay(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	loc, _ := time.LoadLocation("Africa/Lagos")
	start := time.Date(2026, 12, 5, 23, 0, 0, 0, loc)
	var batch []Sample
	for i := 0; i < 120; i++ {
		batch = append(batch, Sample{At: start.Add(time.Duration(i) * time.Minute), Load: "ac", Watts: 1500, Volts: 230, Amps: 6.5})
	}
	if err := s.AddSamples(ctx, batch); err != nil {
		t.Fatal(err)
	}
	rows, err := s.Energy(ctx, start.Add(-time.Hour), loc)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].Day != "2026-12-05" || rows[1].Day != "2026-12-06" {
		t.Fatalf("expected two Lagos days, got %+v", rows)
	}
	for _, r := range rows {
		if r.KWh < 1.49 || r.KWh > 1.51 {
			t.Fatalf("one hour at 1500W is 1.5kWh, got %+v", r)
		}
	}
}

func TestSeriesBuckets(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	base := time.Unix(1_800_000_000, 0).Truncate(5 * time.Minute)
	var batch []Sample
	for i := 0; i < 10; i++ {
		batch = append(batch, Sample{At: base.Add(time.Duration(i) * time.Minute), Load: "tv", Watts: float64(100 + i*10)})
	}
	s.AddSamples(ctx, batch)
	pts, err := s.Series(ctx, base, 5*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if len(pts) != 2 || pts[0].Watts != 120 || pts[1].Watts != 170 {
		t.Fatalf("bad buckets %+v", pts)
	}
}

func TestSourceSegments(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	t0 := time.Unix(1_800_000_000, 0)
	s.AddSource(ctx, t0.Add(-time.Hour), "grid")
	s.AddSource(ctx, t0.Add(10*time.Minute), "inverter")
	s.AddSource(ctx, t0.Add(20*time.Minute), "inverter")
	s.AddSource(ctx, t0.Add(40*time.Minute), "generator")
	segs, err := s.Sources(ctx, t0, t0.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	want := []Segment{
		{"grid", t0.Unix(), t0.Add(10 * time.Minute).Unix()},
		{"inverter", t0.Add(10 * time.Minute).Unix(), t0.Add(40 * time.Minute).Unix()},
		{"generator", t0.Add(40 * time.Minute).Unix(), t0.Add(time.Hour).Unix()},
	}
	if len(segs) != len(want) {
		t.Fatalf("got %+v", segs)
	}
	for i := range want {
		if segs[i] != want[i] {
			t.Fatalf("segment %d: got %+v want %+v", i, segs[i], want[i])
		}
	}
}

func TestPruneKeepsSourceBeforeCutoff(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	t0 := time.Unix(1_800_000_000, 0)
	s.AddSource(ctx, t0.Add(-48*time.Hour), "generator")
	s.AddSource(ctx, t0.Add(-30*time.Hour), "grid")
	s.AddEvent(ctx, Event{At: t0.Add(-30 * time.Hour).Unix(), Kind: "shed", Detail: "old"})
	s.AddEvent(ctx, Event{At: t0.Unix(), Kind: "shed", Detail: "new"})
	if err := s.Prune(ctx, t0.Add(-24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	segs, _ := s.Sources(ctx, t0.Add(-time.Hour), t0)
	if len(segs) != 1 || segs[0].Source != "grid" {
		t.Fatalf("grid must survive as the source at the cutoff: %+v", segs)
	}
	ev, _ := s.Events(ctx, 10)
	if len(ev) != 1 || ev[0].Detail != "new" {
		t.Fatalf("got %+v", ev)
	}
}
