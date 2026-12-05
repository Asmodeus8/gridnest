package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Asmodeus8/gridnest/hub/internal/config"
	"github.com/Asmodeus8/gridnest/hub/internal/rules"
	"github.com/Asmodeus8/gridnest/hub/internal/store"
)

type Publisher interface {
	Publish(topic string, payload []byte, retain bool, qos byte) error
}

type Meter struct {
	Volts float64 `json:"v"`
	Amps  float64 `json:"a"`
	Watts float64 `json:"w"`
	Wh    float64 `json:"wh"`
	Hz    float64 `json:"hz"`
	PF    float64 `json:"pf"`
	Trip  bool    `json:"trip"`
}

type NodeStatus struct {
	Online bool   `json:"online"`
	FW     string `json:"fw,omitempty"`
	IP     string `json:"ip,omitempty"`
	RSSI   int    `json:"rssi,omitempty"`
	Uptime int64  `json:"uptime,omitempty"`
	Heap   int64  `json:"heap,omitempty"`
	Reset  string `json:"reset,omitempty"`
	OTA    string `json:"ota,omitempty"`
}

type node struct {
	id       string
	status   NodeStatus
	lastSeen time.Time
}

type acc struct {
	n       int
	w, v, a float64
}

type load struct {
	cfg      config.Load
	state    rules.LoadState
	decision rules.Decision
	meter    Meter
	meterAt  time.Time
	lastCmd  time.Time
	acc      acc
}

type Hub struct {
	cfg   *config.Config
	store *store.Store
	pub   Publisher
	log   *slog.Logger
	now   func() time.Time

	mu          sync.Mutex
	loads       []*load
	byID        map[string]*load
	bySlot      map[string]*load
	nodes       map[string]*node
	source      rules.Source
	sourceSince time.Time
	soc         float64
	hasSOC      bool
	socAt       time.Time
	minute      time.Time

	outbox []outMsg

	subMu sync.Mutex
	subs  map[chan []byte]struct{}
}

type outMsg struct {
	topic   string
	payload []byte
	retain  bool
}

func (h *Hub) send(topic string, payload []byte, retain bool) {
	if h.pub != nil {
		h.outbox = append(h.outbox, outMsg{topic, payload, retain})
	}
}

func (h *Hub) unlock() {
	out := h.outbox
	h.outbox = nil
	h.mu.Unlock()
	for _, m := range out {
		if err := h.pub.Publish(m.topic, m.payload, m.retain, 1); err != nil {
			h.log.Error("publish", "topic", m.topic, "err", err)
		}
	}
}

const (
	commandRetry = 5 * time.Second
	meterStale   = 45 * time.Second
	socStale     = 10 * time.Minute
)

func New(cfg *config.Config, st *store.Store, pub Publisher, log *slog.Logger) *Hub {
	h := &Hub{
		cfg:    cfg,
		store:  st,
		pub:    pub,
		log:    log,
		now:    time.Now,
		byID:   map[string]*load{},
		bySlot: map[string]*load{},
		nodes:  map[string]*node{},
		source: rules.Unknown,
		subs:   map[chan []byte]struct{}{},
	}
	for _, c := range cfg.Loads {
		l := &load{cfg: c}
		h.loads = append(h.loads, l)
		h.byID[c.ID] = l
		h.bySlot[slot(c.Node, c.Channel)] = l
	}
	for _, id := range cfg.Nodes() {
		h.nodes[id] = &node{id: id}
	}
	return h
}

func (h *Hub) SetClock(now func() time.Time) { h.now = now }

func slot(node string, ch int) string { return node + "/" + strconv.Itoa(ch) }

func (h *Hub) Restore(ctx context.Context) {
	src, at, err := h.store.LastSource(ctx)
	if err == nil && src != "" {
		h.source = rules.Source(src)
		h.sourceSince = at
	}
}

func (h *Hub) Handle(topic string, payload []byte) {
	parts := strings.Split(topic, "/")
	if len(parts) < 3 || parts[0] != "gridnest" {
		return
	}
	now := h.now()
	h.mu.Lock()
	defer h.unlock()

	if parts[1] == "site" && parts[2] == "soc" {
		h.handleSOC(now, payload)
		return
	}
	n, ok := h.nodes[parts[1]]
	if !ok {
		return
	}
	switch {
	case len(parts) == 3 && parts[2] == "status":
		h.handleStatus(now, n, payload)
	case len(parts) == 3 && parts[2] == "source":
		n.lastSeen = now
		if n.id == h.cfg.SourceNode {
			h.handleSource(now, payload)
		}
	case len(parts) == 4 && parts[2] == "ota" && parts[3] == "status":
		h.event(now, "ota", "", fmt.Sprintf("%s: %s", n.id, string(payload)))
	case len(parts) == 5 && parts[2] == "ch":
		ch, err := strconv.Atoi(parts[3])
		if err != nil {
			return
		}
		l, ok := h.bySlot[slot(n.id, ch)]
		if !ok {
			return
		}
		n.lastSeen = now
		switch parts[4] {
		case "meter":
			h.handleMeter(now, l, payload)
		case "state":
			on := strings.TrimSpace(string(payload)) == "1"
			if on != l.state.Relay {
				l.state.Relay = on
			}
			l.state.Online = true
		}
	}
}

func (h *Hub) handleStatus(now time.Time, n *node, payload []byte) {
	var s NodeStatus
	if err := json.Unmarshal(payload, &s); err != nil {
		return
	}
	was := n.status.Online
	n.status = s
	n.lastSeen = now
	if s.Online && !was {
		h.event(now, "node", "", n.id+" online, firmware "+orDash(s.FW))
		h.pushNodeConfig(n.id)
	}
	if !s.Online && was {
		h.event(now, "node", "", n.id+" offline")
	}
	for _, l := range h.loads {
		if l.cfg.Node == n.id {
			l.state.Online = s.Online
			if !s.Online {
				l.state.Relay = false
				l.state.PowerW = 0
			}
		}
	}
}

func (h *Hub) handleSource(now time.Time, payload []byte) {
	var s struct {
		Grid bool `json:"grid"`
		Gen  bool `json:"gen"`
	}
	if err := json.Unmarshal(payload, &s); err != nil {
		return
	}
	src := rules.Inverter
	switch {
	case s.Grid:
		src = rules.Grid
	case s.Gen:
		src = rules.Generator
	}
	if src == h.source {
		return
	}
	prev := h.source
	h.source = src
	h.sourceSince = now
	if h.store != nil {
		h.store.AddSource(context.Background(), now, string(src))
	}
	h.event(now, "source", "", fmt.Sprintf("%s → %s", label(prev), label(src)))
}

func (h *Hub) handleSOC(now time.Time, payload []byte) {
	raw := strings.TrimSpace(string(payload))
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		var obj struct {
			SOC *float64 `json:"soc"`
		}
		if json.Unmarshal(payload, &obj) != nil || obj.SOC == nil {
			return
		}
		v = *obj.SOC
	}
	if v < 0 || v > 100 || math.IsNaN(v) {
		return
	}
	h.soc, h.hasSOC, h.socAt = v, true, now
}

func (h *Hub) handleMeter(now time.Time, l *load, payload []byte) {
	var m Meter
	if err := json.Unmarshal(payload, &m); err != nil {
		return
	}
	if m.Trip && !l.meter.Trip {
		h.event(now, "trip", l.cfg.ID, fmt.Sprintf("%s tripped at %.0f W", l.cfg.Name, m.Watts))
	}
	l.meter = m
	l.meterAt = now
	l.state.PowerW = m.Watts
	l.state.Online = true
	l.acc.n++
	l.acc.w += m.Watts
	l.acc.v += m.Volts
	l.acc.a += m.Amps
}

func (h *Hub) pushNodeConfig(nodeID string) {
	var chans []*load
	for _, l := range h.loads {
		if l.cfg.Node == nodeID {
			chans = append(chans, l)
		}
	}
	if len(chans) == 0 {
		return
	}
	n := 0
	for _, l := range chans {
		if l.cfg.Channel+1 > n {
			n = l.cfg.Channel + 1
		}
	}
	failsafe := make([]int, n)
	trip := make([]float64, n)
	for _, l := range chans {
		if l.cfg.Failsafe {
			failsafe[l.cfg.Channel] = 1
		}
		trip[l.cfg.Channel] = l.cfg.TripW
	}
	body, _ := json.Marshal(map[string]any{"channels": n, "failsafe": failsafe, "trip_w": trip})
	h.send("gridnest/"+nodeID+"/config", body, true)
}

func (h *Hub) Tick(ctx context.Context) {
	now := h.now()
	h.mu.Lock()

	for _, n := range h.nodes {
		if n.status.Online && !n.lastSeen.IsZero() && now.Sub(n.lastSeen) > 3*meterStale {
			n.status.Online = false
			h.event(now, "node", "", n.id+" silent, marked offline")
			for _, l := range h.loads {
				if l.cfg.Node == n.id {
					l.state.Online = false
					l.state.Relay = false
					l.state.PowerW = 0
				}
			}
		}
	}
	for _, l := range h.loads {
		if !l.meterAt.IsZero() && now.Sub(l.meterAt) > meterStale {
			l.state.PowerW = 0
		}
		if l.state.Override != nil && !now.Before(l.state.Override.Until) {
			l.state.Override = nil
			h.event(now, "override", l.cfg.ID, l.cfg.Name+" override expired")
		}
	}
	if h.hasSOC && now.Sub(h.socAt) > socStale {
		h.hasSOC = false
	}

	states := make(map[string]rules.LoadState, len(h.loads))
	for _, l := range h.loads {
		states[l.cfg.ID] = l.state
	}
	site := rules.Site{Source: h.source, SOC: h.soc, HasSOC: h.hasSOC}
	decisions := rules.Evaluate(now.In(h.cfg.Location), site, h.cfg.RuleLoads(), states, h.cfg.Policy)

	for _, l := range h.loads {
		d := decisions[l.cfg.ID]
		prev := l.decision
		if d.Shed && (!l.state.Shed || l.state.ShedWhy != d.Reason) {
			l.state.Shed, l.state.ShedWhy, l.state.ShedSince = true, d.Reason, now
			h.event(now, "shed", l.cfg.ID, fmt.Sprintf("%s shed: %s", l.cfg.Name, describe(d.Reason, site)))
		} else if !d.Shed && l.state.Shed {
			l.state.Shed, l.state.ShedWhy = false, ""
			h.event(now, "restore", l.cfg.ID, l.cfg.Name+" restored")
		}
		if !d.Shed && prev.Reason != "" && d.On != prev.On && (d.Reason == rules.ReasonSchedule || d.Reason == rules.ReasonOffWindow) {
			state := "off"
			if d.On {
				state = "on"
			}
			h.event(now, "schedule", l.cfg.ID, fmt.Sprintf("%s scheduled %s", l.cfg.Name, state))
		}
		l.decision = d
		if l.state.Online && d.On != l.state.Relay && now.Sub(l.lastCmd) >= commandRetry {
			v := "0"
			if d.On {
				v = "1"
			}
			h.send(fmt.Sprintf("gridnest/%s/ch/%d/set", l.cfg.Node, l.cfg.Channel), []byte(v), false)
			l.lastCmd = now
		}
	}

	var samples []store.Sample
	m := now.Truncate(time.Minute)
	if h.minute.IsZero() {
		h.minute = m
	}
	if m.After(h.minute) {
		for _, l := range h.loads {
			if l.acc.n == 0 {
				continue
			}
			k := float64(l.acc.n)
			samples = append(samples, store.Sample{At: h.minute, Load: l.cfg.ID, Watts: l.acc.w / k, Volts: l.acc.v / k, Amps: l.acc.a / k})
			l.acc = acc{}
		}
		h.minute = m
	}
	snapshot := h.snapshotLocked(now)
	h.unlock()

	if len(samples) > 0 && h.store != nil {
		if err := h.store.AddSamples(ctx, samples); err != nil {
			h.log.Error("store samples", "err", err)
		}
	}
	h.broadcast(snapshot)
}

func describe(reason string, site rules.Site) string {
	switch reason {
	case rules.ShedOverload:
		return "over " + label(site.Source) + " capacity"
	case rules.ShedBattery:
		return fmt.Sprintf("battery at %.0f%%", site.SOC)
	case rules.ShedSource:
		return "not allowed on " + label(site.Source)
	}
	return reason
}

func label(s rules.Source) string {
	switch s {
	case rules.Grid:
		return "grid"
	case rules.Generator:
		return "generator"
	case rules.Inverter:
		return "inverter"
	}
	return "unknown"
}

func orDash(s string) string {
	if s == "" {
		return "—"
	}
	return s
}

func (h *Hub) event(now time.Time, kind, loadID, detail string) {
	e := store.Event{At: now.Unix(), Kind: kind, Load: loadID, Detail: detail}
	if h.store != nil {
		if err := h.store.AddEvent(context.Background(), e); err != nil {
			h.log.Error("store event", "err", err)
		}
	}
	h.log.Info(detail, "kind", kind)
	body, _ := json.Marshal(map[string]any{"type": "event", "event": e})
	go h.broadcast(body)
}

var ErrUnknownLoad = fmt.Errorf("unknown load")

func (h *Hub) SetOverride(id string, on bool, d time.Duration) error {
	h.mu.Lock()
	defer h.unlock()
	l, ok := h.byID[id]
	if !ok {
		return ErrUnknownLoad
	}
	now := h.now()
	l.state.Override = &rules.Override{On: on, Until: now.Add(d)}
	l.lastCmd = time.Time{}
	state := "off"
	if on {
		state = "on"
	}
	h.event(now, "override", id, fmt.Sprintf("%s forced %s for %s", l.cfg.Name, state, human(d)))
	return nil
}

func (h *Hub) ClearOverride(id string) error {
	h.mu.Lock()
	defer h.unlock()
	l, ok := h.byID[id]
	if !ok {
		return ErrUnknownLoad
	}
	if l.state.Override != nil {
		l.state.Override = nil
		l.lastCmd = time.Time{}
		h.event(h.now(), "override", id, l.cfg.Name+" back to automatic")
	}
	return nil
}

func (h *Hub) SendOTA(nodeID, url, sha string) error {
	h.mu.Lock()
	defer h.unlock()
	if _, ok := h.nodes[nodeID]; !ok {
		return fmt.Errorf("unknown node")
	}
	body, _ := json.Marshal(map[string]string{"url": url, "sha256": sha})
	h.send("gridnest/"+nodeID+"/ota", body, false)
	h.event(h.now(), "ota", "", nodeID+": update sent")
	return nil
}

func human(d time.Duration) string {
	if d >= time.Hour && d%time.Hour == 0 {
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return fmt.Sprintf("%dm", int(d.Minutes()))
}

type LoadView struct {
	ID       string         `json:"id"`
	Name     string         `json:"name"`
	Node     string         `json:"node"`
	Channel  int            `json:"channel"`
	Priority string         `json:"priority"`
	RatedW   float64        `json:"ratedW"`
	Watts    float64        `json:"w"`
	Volts    float64        `json:"v"`
	Amps     float64        `json:"a"`
	PF       float64        `json:"pf"`
	Relay    bool           `json:"relay"`
	Want     bool           `json:"want"`
	Reason   string         `json:"reason"`
	Shed     bool           `json:"shed"`
	Online   bool           `json:"online"`
	Trip     bool           `json:"trip"`
	Override *OverrideView  `json:"override"`
	Schedule []ScheduleView `json:"schedule"`
}

type OverrideView struct {
	On    bool  `json:"on"`
	Until int64 `json:"until"`
}

type ScheduleView struct {
	Days []string `json:"days,omitempty"`
	On   string   `json:"on"`
	Off  string   `json:"off"`
}

type NodeView struct {
	ID       string `json:"id"`
	Online   bool   `json:"online"`
	FW       string `json:"fw"`
	IP       string `json:"ip"`
	RSSI     int    `json:"rssi"`
	Uptime   int64  `json:"uptime"`
	LastSeen int64  `json:"lastSeen"`
	OTA      string `json:"ota,omitempty"`
}

type SiteView struct {
	Name     string             `json:"name"`
	Source   string             `json:"source"`
	Since    int64              `json:"since"`
	SOC      *float64           `json:"soc"`
	TotalW   float64            `json:"totalW"`
	Capacity float64            `json:"capacity"`
	ShedAt   float64            `json:"shedAt"`
	Caps     map[string]float64 `json:"caps"`
	Tariff   float64            `json:"tariff"`
	Currency string             `json:"currency"`
	TZ       string             `json:"tz"`
}

type PolicyView struct {
	Comfort float64 `json:"comfort"`
	Heavy   float64 `json:"heavy"`
}

type State struct {
	Type   string     `json:"type"`
	Policy PolicyView `json:"policy"`
	At     int64      `json:"t"`
	Site   SiteView   `json:"site"`
	Loads  []LoadView `json:"loads"`
	Nodes  []NodeView `json:"nodes"`
}

var dayNames = []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}

func clock(m int) string { return fmt.Sprintf("%02d:%02d", m/60, m%60) }

func (h *Hub) State() State {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.stateLocked(h.now())
}

func (h *Hub) stateLocked(now time.Time) State {
	s := State{Type: "state", At: now.Unix(), Policy: PolicyView{Comfort: h.cfg.Policy.SOCShedComfort, Heavy: h.cfg.Policy.SOCShedHeavy}}
	caps := map[string]float64{}
	for k, v := range h.cfg.Policy.Capacity {
		caps[string(k)] = v
	}
	s.Site = SiteView{
		Name: h.cfg.SiteName, Source: string(h.source), Capacity: h.cfg.Policy.Capacity[h.source],
		ShedAt: h.cfg.Policy.ShedAt, Caps: caps, Tariff: h.cfg.Tariff, Currency: h.cfg.Currency,
		TZ: h.cfg.Location.String(),
	}
	if !h.sourceSince.IsZero() {
		s.Site.Since = h.sourceSince.Unix()
	}
	if h.hasSOC {
		v := h.soc
		s.Site.SOC = &v
	}
	for _, l := range h.loads {
		v := LoadView{
			ID: l.cfg.ID, Name: l.cfg.Name, Node: l.cfg.Node, Channel: l.cfg.Channel,
			Priority: l.cfg.Priority.String(), RatedW: l.cfg.RatedW,
			Relay: l.state.Relay, Want: l.decision.On, Reason: l.decision.Reason, Shed: l.decision.Shed,
			Online: l.state.Online, Trip: l.meter.Trip, Schedule: []ScheduleView{},
		}
		if l.state.Online && !l.meterAt.IsZero() && now.Sub(l.meterAt) <= meterStale {
			v.Watts, v.Volts, v.Amps, v.PF = l.meter.Watts, l.meter.Volts, l.meter.Amps, l.meter.PF
			if l.state.Relay {
				s.Site.TotalW += l.meter.Watts
			}
		}
		if o := l.state.Override; o != nil {
			v.Override = &OverrideView{On: o.On, Until: o.Until.Unix()}
		}
		for _, w := range l.cfg.Schedule {
			sv := ScheduleView{On: clock(w.On), Off: clock(w.Off)}
			for _, d := range w.Days {
				sv.Days = append(sv.Days, dayNames[d])
			}
			v.Schedule = append(v.Schedule, sv)
		}
		s.Loads = append(s.Loads, v)
	}
	for _, n := range h.nodes {
		nv := NodeView{ID: n.id, Online: n.status.Online, FW: n.status.FW, IP: n.status.IP, RSSI: n.status.RSSI, Uptime: n.status.Uptime, OTA: n.status.OTA}
		if !n.lastSeen.IsZero() {
			nv.LastSeen = n.lastSeen.Unix()
		}
		s.Nodes = append(s.Nodes, nv)
	}
	sort.Slice(s.Nodes, func(i, j int) bool { return s.Nodes[i].ID < s.Nodes[j].ID })
	return s
}

func (h *Hub) snapshotLocked(now time.Time) []byte {
	b, _ := json.Marshal(h.stateLocked(now))
	return b
}

func (h *Hub) Subscribe() (chan []byte, func()) {
	ch := make(chan []byte, 16)
	h.subMu.Lock()
	h.subs[ch] = struct{}{}
	h.subMu.Unlock()
	return ch, func() {
		h.subMu.Lock()
		delete(h.subs, ch)
		h.subMu.Unlock()
	}
}

func (h *Hub) broadcast(msg []byte) {
	h.subMu.Lock()
	defer h.subMu.Unlock()
	for ch := range h.subs {
		select {
		case ch <- msg:
		default:
		}
	}
}

func (h *Hub) Run(ctx context.Context) {
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	prune := time.NewTicker(time.Hour)
	defer prune.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			h.Tick(ctx)
		case <-prune.C:
			if h.store != nil {
				cutoff := h.now().AddDate(0, 0, -h.cfg.Retention)
				if err := h.store.Prune(ctx, cutoff); err != nil {
					h.log.Error("prune", "err", err)
				}
			}
		}
	}
}
