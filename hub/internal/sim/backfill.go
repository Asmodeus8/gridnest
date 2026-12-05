package sim

import (
	"context"
	"fmt"
	"time"

	"github.com/Asmodeus8/gridnest/hub/internal/config"
	"github.com/Asmodeus8/gridnest/hub/internal/rules"
	"github.com/Asmodeus8/gridnest/hub/internal/store"
)

func Backfill(ctx context.Context, cfg *config.Config, st *store.Store, from, to time.Time, seed uint64) (*Site, error) {
	site := NewSite(seed, from)
	states := map[string]rules.LoadState{}
	for _, l := range cfg.Loads {
		states[l.ID] = rules.LoadState{Relay: true, Online: true}
	}
	loads := cfg.RuleLoads()
	var prevSource rules.Source
	var batch []store.Sample
	flush := func() error {
		err := st.AddSamples(ctx, batch)
		batch = batch[:0]
		return err
	}
	for t := from.Truncate(time.Minute); t.Before(to); t = t.Add(time.Minute) {
		local := t.In(cfg.Location)
		site.StepSource(local)
		if site.Source != prevSource {
			if err := st.AddSource(ctx, t, string(site.Source)); err != nil {
				return nil, err
			}
			if prevSource != "" {
				st.AddEvent(ctx, store.Event{At: t.Unix(), Kind: "source", Detail: fmt.Sprintf("%s → %s", prevSource, site.Source)})
			}
			prevSource = site.Source
		}
		volts := Volts(site.Rand(), site.Source)
		for _, l := range cfg.Loads {
			s := states[l.ID]
			s.PowerW = 0
			if s.Relay {
				s.PowerW = site.Demand(l, local)
			}
			states[l.ID] = s
		}
		d := rules.Evaluate(local, rules.Site{Source: site.Source, SOC: site.SOC, HasSOC: true}, loads, states, cfg.Policy)
		total := 0.0
		for _, l := range cfg.Loads {
			s := states[l.ID]
			dec := d[l.ID]
			if dec.Shed && (!s.Shed || s.ShedWhy != dec.Reason) {
				s.Shed, s.ShedWhy, s.ShedSince = true, dec.Reason, t
				st.AddEvent(ctx, store.Event{At: t.Unix(), Kind: "shed", Load: l.ID, Detail: fmt.Sprintf("%s shed: %s", l.Name, shedText(dec.Reason, site))})
			} else if !dec.Shed && s.Shed {
				s.Shed, s.ShedWhy = false, ""
				st.AddEvent(ctx, store.Event{At: t.Unix(), Kind: "restore", Load: l.ID, Detail: l.Name + " restored"})
			}
			if s.Relay && !dec.On {
				s.PowerW = 0
			}
			if !s.Relay && dec.On {
				s.PowerW = site.Demand(l, local)
			}
			s.Relay = dec.On
			states[l.ID] = s
			if s.Relay {
				total += s.PowerW
			}
			batch = append(batch, store.Sample{At: t, Load: l.ID, Watts: s.PowerW, Volts: volts, Amps: s.PowerW / volts})
		}
		site.StepBattery(time.Minute, total)
		if len(batch) > 5000 {
			if err := flush(); err != nil {
				return nil, err
			}
		}
	}
	return site, flush()
}

func shedText(reason string, s *Site) string {
	switch reason {
	case rules.ShedOverload:
		return "over " + string(s.Source) + " capacity"
	case rules.ShedBattery:
		return fmt.Sprintf("battery at %.0f%%", s.SOC)
	case rules.ShedSource:
		return "not allowed on " + string(s.Source)
	}
	return reason
}
