package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	_ "time/tzdata"

	paho "github.com/eclipse/paho.mqtt.golang"

	"github.com/Asmodeus8/gridnest/hub/internal/config"
	"github.com/Asmodeus8/gridnest/hub/internal/rules"
	"github.com/Asmodeus8/gridnest/hub/internal/sim"
	"github.com/Asmodeus8/gridnest/hub/internal/store"
)

type channel struct {
	load  config.Load
	relay bool
	trip  bool
	watts float64
	wh    float64
}

type node struct {
	id       string
	client   paho.Client
	mu       sync.Mutex
	channels map[int]*channel
	tripW    map[int]float64
	started  time.Time
	host     int
}

func main() {
	cfgPath := flag.String("config", "gridnest.example.yaml", "hub config file")
	brokerURL := flag.String("broker", "tcp://localhost:1883", "MQTT broker")
	dbPath := flag.String("backfill-db", "", "write simulated history into this hub database, then go live")
	days := flag.Int("backfill-days", 7, "days of history to backfill")
	seed := flag.Uint64("seed", 2026, "random seed")
	period := flag.Duration("period", 5*time.Second, "meter publish period")
	only := flag.Bool("backfill-only", false, "exit after backfilling")
	flag.Parse()

	log := slog.New(slog.NewTextHandler(os.Stdout, nil))
	cfg, err := config.Read(*cfgPath)
	if err != nil {
		log.Error("config", "err", err)
		os.Exit(1)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	now := time.Now()
	site := sim.NewSite(*seed, now)
	if *dbPath != "" {
		st, err := store.Open(*dbPath)
		if err != nil {
			log.Error("db", "err", err)
			os.Exit(1)
		}
		started := time.Now()
		site, err = sim.Backfill(ctx, cfg, st, now.AddDate(0, 0, -*days), now, *seed)
		st.Close()
		if err != nil {
			log.Error("backfill", "err", err)
			os.Exit(1)
		}
		log.Info("backfilled", "days", *days, "took", time.Since(started).Round(time.Millisecond))
		if *only {
			return
		}
	}

	nodes := map[string]*node{}
	for i, id := range cfg.Nodes() {
		nodes[id] = &node{id: id, channels: map[int]*channel{}, tripW: map[int]float64{}, started: now, host: 31 + i}
	}
	for _, l := range cfg.Loads {
		nodes[l.Node].channels[l.Channel] = &channel{load: l, relay: l.Failsafe}
	}
	for _, n := range nodes {
		if err := n.connect(*brokerURL, cfg.MQTTUsers[n.id], log); err != nil {
			log.Error("connect", "node", n.id, "err", err)
			os.Exit(1)
		}
	}
	siteClient := paho.NewClient(paho.NewClientOptions().AddBroker(*brokerURL).SetClientID("gridnest-sim").
		SetUsername("gridnest-sim").SetPassword(cfg.MQTTUsers["gridnest-sim"]).SetAutoReconnect(true))
	if t := siteClient.Connect(); t.Wait() && t.Error() != nil {
		log.Error("connect site", "err", t.Error())
		os.Exit(1)
	}
	log.Info("simulating", "nodes", len(nodes), "loads", len(cfg.Loads))

	tick := time.NewTicker(*period)
	defer tick.Stop()
	last := time.Now()
	var lastSource rules.Source
	sourceAt := time.Time{}
	socAt := time.Time{}
	for {
		select {
		case <-ctx.Done():
			for _, n := range nodes {
				n.client.Publish("gridnest/"+n.id+"/status", 1, true, `{"online":false}`).Wait()
				n.client.Disconnect(200)
			}
			siteClient.Disconnect(200)
			return
		case t := <-tick.C:
			dt := t.Sub(last)
			last = t
			local := t.In(cfg.Location)
			site.StepSource(local)
			volts := sim.Volts(site.Rand(), site.Source)
			total := 0.0
			for _, n := range nodes {
				total += n.step(local, dt, site, volts)
			}
			site.StepBattery(dt, total)
			if src := nodes[cfg.SourceNode]; src != nil && (site.Source != lastSource || t.Sub(sourceAt) > 30*time.Second) {
				body := fmt.Sprintf(`{"grid":%t,"gen":%t}`, site.Source == rules.Grid, site.Source == rules.Generator)
				src.client.Publish("gridnest/"+src.id+"/source", 1, true, body)
				lastSource, sourceAt = site.Source, t
			}
			if t.Sub(socAt) >= 15*time.Second {
				siteClient.Publish("gridnest/site/soc", 0, true, strconv.FormatFloat(site.SOC, 'f', 1, 64))
				socAt = t
			}
			for _, n := range nodes {
				n.status(site)
			}
		}
	}
}

func (n *node) connect(url, password string, log *slog.Logger) error {
	opts := paho.NewClientOptions().AddBroker(url).SetClientID(n.id).SetUsername(n.id).SetPassword(password).
		SetAutoReconnect(true).SetConnectRetry(true).SetConnectRetryInterval(2*time.Second).
		SetWill("gridnest/"+n.id+"/status", `{"online":false}`, 1, true)
	opts.SetOnConnectHandler(func(c paho.Client) {
		c.Subscribe("gridnest/"+n.id+"/ch/+/set", 1, n.onSet)
		c.Subscribe("gridnest/"+n.id+"/config", 1, n.onConfig)
		n.mu.Lock()
		for ch, c2 := range n.channels {
			c.Publish(fmt.Sprintf("gridnest/%s/ch/%d/state", n.id, ch), 1, true, boolStr(c2.relay))
		}
		n.mu.Unlock()
		log.Info("node connected", "node", n.id)
	})
	n.client = paho.NewClient(opts)
	t := n.client.Connect()
	t.Wait()
	return t.Error()
}

func boolStr(b bool) string {
	if b {
		return "1"
	}
	return "0"
}

func (n *node) onSet(c paho.Client, m paho.Message) {
	parts := strings.Split(m.Topic(), "/")
	if len(parts) != 5 {
		return
	}
	ch, err := strconv.Atoi(parts[3])
	if err != nil {
		return
	}
	n.mu.Lock()
	x, ok := n.channels[ch]
	if ok {
		x.relay = string(m.Payload()) == "1"
		if x.relay {
			x.trip = false
		}
	}
	n.mu.Unlock()
	if ok {
		c.Publish(fmt.Sprintf("gridnest/%s/ch/%d/state", n.id, ch), 1, true, boolStr(x.relay))
	}
}

func (n *node) onConfig(c paho.Client, m paho.Message) {
	var cfg struct {
		TripW []float64 `json:"trip_w"`
	}
	if json.Unmarshal(m.Payload(), &cfg) != nil {
		return
	}
	n.mu.Lock()
	for i, w := range cfg.TripW {
		n.tripW[i] = w
	}
	n.mu.Unlock()
}

func (n *node) step(now time.Time, dt time.Duration, site *sim.Site, volts float64) float64 {
	n.mu.Lock()
	defer n.mu.Unlock()
	total := 0.0
	for ch, x := range n.channels {
		x.watts = 0
		if x.relay {
			x.watts = site.Demand(x.load, now)
		}
		if lim := n.tripW[ch]; lim > 0 && x.watts > lim {
			x.trip, x.relay = true, false
			n.client.Publish(fmt.Sprintf("gridnest/%s/ch/%d/state", n.id, ch), 1, true, "0")
		}
		x.wh += x.watts * dt.Hours()
		total += x.watts
		amps := x.watts / volts
		pf := 0.0
		if x.watts > 5 {
			pf = 0.82 + site.Rand().Float64()*0.16
		}
		body := fmt.Sprintf(`{"v":%.1f,"a":%.3f,"w":%.1f,"wh":%.0f,"hz":%.1f,"pf":%.2f,"trip":%t}`,
			volts, amps, x.watts, x.wh, 49.8+site.Rand().Float64()*0.4, pf, x.trip)
		n.client.Publish(fmt.Sprintf("gridnest/%s/ch/%d/meter", n.id, ch), 0, false, body)
	}
	return total
}

func (n *node) status(site *sim.Site) {
	up := int64(time.Since(n.started).Seconds())
	rssi := -48 - site.Rand().IntN(22)
	body := fmt.Sprintf(`{"online":true,"fw":"1.0.0-sim","ip":"192.168.1.%d","rssi":%d,"uptime":%d,"heap":%d,"reset":"poweron"}`,
		n.host, rssi, up, 180000+site.Rand().IntN(9000))
	n.client.Publish("gridnest/"+n.id+"/status", 1, true, body)
}
