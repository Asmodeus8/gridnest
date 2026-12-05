package hub

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Asmodeus8/gridnest/hub/internal/config"
	"github.com/Asmodeus8/gridnest/hub/internal/store"
)

type msg struct {
	topic   string
	payload string
	retain  bool
}

type fakePub struct {
	mu   sync.Mutex
	msgs []msg
}

func (f *fakePub) Publish(topic string, payload []byte, retain bool, qos byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.msgs = append(f.msgs, msg{topic, string(payload), retain})
	return nil
}

func (f *fakePub) take() []msg {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.msgs
	f.msgs = nil
	return out
}

const cfgYAML = `
site:
  timezone: Africa/Lagos
  capacity: {grid: 5000, inverter: 2000, generator: 3000}
policy:
  restore_hold: 1m
  no_heavy_on: [generator]
source_node: node-a
loads:
  - {id: fridge, node: node-a, channel: 0, priority: essential, rated_w: 150}
  - {id: tv, node: node-a, channel: 1, priority: comfort, rated_w: 200}
  - {id: ac, node: node-b, channel: 0, priority: heavy, rated_w: 1500, trip_w: 2000}
`

type rig struct {
	h     *Hub
	pub   *fakePub
	st    *store.Store
	clock time.Time
}

func newRig(t *testing.T) *rig {
	t.Helper()
	cfg, err := config.Parse([]byte(cfgYAML))
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "h.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	r := &rig{pub: &fakePub{}, st: st, clock: time.Date(2026, 12, 7, 14, 0, 0, 0, cfg.Location)}
	r.h = New(cfg, st, r.pub, slog.New(slog.NewTextHandler(io.Discard, nil)))
	r.h.SetClock(func() time.Time { return r.clock })
	return r
}

func (r *rig) send(topic, payload string) { r.h.Handle(topic, []byte(payload)) }

func (r *rig) tick(d time.Duration) []msg {
	r.clock = r.clock.Add(d)
	r.h.Tick(context.Background())
	return r.pub.take()
}

func (r *rig) bootNodes() {
	r.send("gridnest/node-a/status", `{"online":true,"fw":"1.0.0"}`)
	r.send("gridnest/node-b/status", `{"online":true,"fw":"1.0.0"}`)
	r.pub.take()
}

func sets(ms []msg) map[string]string {
	out := map[string]string{}
	for _, m := range ms {
		if strings.HasSuffix(m.topic, "/set") {
			out[m.topic] = m.payload
		}
	}
	return out
}

func TestNodeOnlinePushesRetainedConfig(t *testing.T) {
	r := newRig(t)
	r.send("gridnest/node-b/status", `{"online":true,"fw":"1.2.0"}`)
	ms := r.pub.take()
	if len(ms) != 1 || ms[0].topic != "gridnest/node-b/config" || !ms[0].retain {
		t.Fatalf("expected retained config, got %+v", ms)
	}
	var cfg struct {
		Channels int       `json:"channels"`
		Failsafe []int     `json:"failsafe"`
		TripW    []float64 `json:"trip_w"`
	}
	json.Unmarshal([]byte(ms[0].payload), &cfg)
	if cfg.Channels != 1 || cfg.Failsafe[0] != 0 || cfg.TripW[0] != 2000 {
		t.Fatalf("bad config %+v", cfg)
	}
}

func TestCommandsRelaysToMatchDecision(t *testing.T) {
	r := newRig(t)
	r.bootNodes()
	r.send("gridnest/node-a/source", `{"grid":true}`)
	s := sets(r.tick(2 * time.Second))
	if s["gridnest/node-a/ch/0/set"] != "1" || s["gridnest/node-b/ch/0/set"] != "1" {
		t.Fatalf("all loads should be switched on: %v", s)
	}
	if len(sets(r.tick(2*time.Second))) != 0 {
		t.Fatal("commands must not repeat inside the retry window")
	}
	if len(sets(r.tick(4*time.Second))) == 0 {
		t.Fatal("unacknowledged commands retry after the window")
	}
	for _, x := range []string{"node-a/ch/0", "node-a/ch/1", "node-b/ch/0"} {
		r.send("gridnest/"+x+"/state", "1")
	}
	if s := sets(r.tick(10 * time.Second)); len(s) != 0 {
		t.Fatalf("no commands once relays agree: %v", s)
	}
}

func TestGeneratorShedsHeavyAndLogsEvents(t *testing.T) {
	r := newRig(t)
	r.bootNodes()
	r.send("gridnest/node-a/source", `{"grid":true}`)
	for _, x := range []string{"node-a/ch/0", "node-a/ch/1", "node-b/ch/0"} {
		r.send("gridnest/"+x+"/state", "1")
	}
	r.tick(2 * time.Second)
	r.send("gridnest/node-a/source", `{"grid":false,"gen":true}`)
	s := sets(r.tick(2 * time.Second))
	if s["gridnest/node-b/ch/0/set"] != "0" {
		t.Fatalf("ac must be switched off on generator: %v", s)
	}
	ev, _ := r.st.Events(context.Background(), 10)
	var kinds []string
	for _, e := range ev {
		kinds = append(kinds, e.Kind+":"+e.Detail)
	}
	joined := strings.Join(kinds, "|")
	if !strings.Contains(joined, "source:grid → generator") || !strings.Contains(joined, "shed:ac shed: not allowed on generator") {
		t.Fatalf("missing events: %s", joined)
	}
}

func TestOverloadFromMetersThenRestore(t *testing.T) {
	r := newRig(t)
	r.bootNodes()
	r.send("gridnest/node-a/source", `{"grid":false,"gen":false}`)
	for _, x := range []string{"node-a/ch/0", "node-a/ch/1", "node-b/ch/0"} {
		r.send("gridnest/"+x+"/state", "1")
	}
	r.send("gridnest/node-a/ch/0/meter", `{"w":150,"v":230}`)
	r.send("gridnest/node-a/ch/1/meter", `{"w":200,"v":230}`)
	r.send("gridnest/node-b/ch/0/meter", `{"w":1600,"v":230}`)
	s := sets(r.tick(2 * time.Second))
	if s["gridnest/node-b/ch/0/set"] != "0" {
		t.Fatalf("1950W on a 2000W inverter must shed the ac: %v", s)
	}
	r.send("gridnest/node-b/ch/0/state", "0")
	r.send("gridnest/node-b/ch/0/meter", `{"w":0,"v":230}`)
	r.send("gridnest/node-a/source", `{"grid":true}`)
	if s := sets(r.tick(30 * time.Second)); s["gridnest/node-b/ch/0/set"] == "1" {
		t.Fatal("restore waits for the hold time")
	}
	r.send("gridnest/node-a/ch/0/meter", `{"w":150,"v":230}`)
	r.send("gridnest/node-a/ch/1/meter", `{"w":200,"v":230}`)
	if s := sets(r.tick(time.Minute)); s["gridnest/node-b/ch/0/set"] != "1" {
		t.Fatalf("ac returns on grid after the hold: %v", s)
	}
}

func TestOverrideAndOfflineNode(t *testing.T) {
	r := newRig(t)
	r.bootNodes()
	r.send("gridnest/node-a/source", `{"grid":true}`)
	r.send("gridnest/node-a/ch/1/state", "1")
	if err := r.h.SetOverride("tv", false, 30*time.Minute); err != nil {
		t.Fatal(err)
	}
	if s := sets(r.tick(time.Second)); s["gridnest/node-a/ch/1/set"] != "0" {
		t.Fatalf("override must switch tv off: %v", s)
	}
	st := r.h.State()
	for _, l := range st.Loads {
		if l.ID == "tv" && (l.Override == nil || l.Reason != "override") {
			t.Fatalf("state must show override: %+v", l)
		}
	}
	r.send("gridnest/node-b/status", `{"online":false}`)
	if s := sets(r.tick(10 * time.Second)); s["gridnest/node-b/ch/0/set"] != "" {
		t.Fatal("never command an offline node")
	}
	if err := r.h.SetOverride("nope", true, time.Minute); err != ErrUnknownLoad {
		t.Fatal("unknown load must error")
	}
}

func TestMinuteSamplesAreAveraged(t *testing.T) {
	r := newRig(t)
	r.bootNodes()
	r.send("gridnest/node-a/ch/0/state", "1")
	r.tick(0)
	r.send("gridnest/node-a/ch/0/meter", `{"w":100,"v":230,"a":0.43}`)
	r.send("gridnest/node-a/ch/0/meter", `{"w":200,"v":230,"a":0.87}`)
	r.tick(time.Minute)
	pts, err := r.st.Series(context.Background(), r.clock.Add(-time.Hour), time.Minute)
	if err != nil || len(pts) != 1 || pts[0].Watts != 150 {
		t.Fatalf("want one 150W sample, got %+v %v", pts, err)
	}
}

func TestSOCParsing(t *testing.T) {
	r := newRig(t)
	r.send("gridnest/site/soc", "57.5")
	if s := r.h.State(); s.Site.SOC == nil || *s.Site.SOC != 57.5 {
		t.Fatal("plain number")
	}
	r.send("gridnest/site/soc", `{"soc":44}`)
	if s := r.h.State(); *s.Site.SOC != 44 {
		t.Fatal("json object")
	}
	r.send("gridnest/site/soc", "140")
	if s := r.h.State(); *s.Site.SOC != 44 {
		t.Fatal("out of range is ignored")
	}
}
