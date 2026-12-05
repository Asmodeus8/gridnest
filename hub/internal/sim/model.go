package sim

import (
	"math"
	"math/rand/v2"
	"strings"
	"time"

	"github.com/Asmodeus8/gridnest/hub/internal/config"
	"github.com/Asmodeus8/gridnest/hub/internal/rules"
)

type Site struct {
	rng        *rand.Rand
	Source     rules.Source
	until      time.Time
	SOC        float64
	BatteryKWh float64
	ChargeW    float64
	duty       map[string]*cycle
	burstUntil map[string]time.Time
	nextBurst  map[string]time.Time
}

type cycle struct {
	on    bool
	until time.Time
}

func NewSite(seed uint64, start time.Time) *Site {
	s := &Site{
		rng:        rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15)),
		Source:     rules.Grid,
		SOC:        82,
		BatteryKWh: 10.24,
		ChargeW:    1800,
		duty:       map[string]*cycle{},
		burstUntil: map[string]time.Time{},
		nextBurst:  map[string]time.Time{},
	}
	s.until = start.Add(s.span(3, 7))
	return s
}

func (s *Site) span(minH, maxH float64) time.Duration {
	h := minH + s.rng.Float64()*(maxH-minH)
	return time.Duration(h * float64(time.Hour))
}

func (s *Site) StepSource(now time.Time) {
	hour := now.Hour()
	if s.Source == rules.Generator && (hour >= 23 || hour < 6) {
		s.Source = rules.Inverter
		s.until = now.Add(s.span(1, 4))
		return
	}
	if now.Before(s.until) {
		if s.Source == rules.Inverter && s.SOC < 25 && hour >= 7 && hour < 23 {
			s.Source = rules.Generator
			s.until = now.Add(s.span(1.5, 3))
		}
		return
	}
	switch s.Source {
	case rules.Grid:
		evening := hour >= 18 && hour < 23
		if evening && s.rng.Float64() < 0.45 {
			s.Source = rules.Generator
			s.until = now.Add(s.span(2, 4))
		} else {
			s.Source = rules.Inverter
			s.until = now.Add(s.span(1, 5))
		}
	default:
		s.Source = rules.Grid
		s.until = now.Add(s.span(2, 8))
	}
}

func (s *Site) StepBattery(dt time.Duration, totalW float64) {
	h := dt.Hours()
	switch s.Source {
	case rules.Inverter:
		s.SOC -= totalW * 1.08 * h / (s.BatteryKWh * 1000) * 100
	default:
		taper := 1.0
		if s.SOC > 90 {
			taper = 0.3
		}
		s.SOC += s.ChargeW * taper * h / (s.BatteryKWh * 1000) * 100
	}
	s.SOC = math.Max(8, math.Min(100, s.SOC))
}

func (s *Site) thermostat(id string, now time.Time, onMin, offMin float64) bool {
	c := s.duty[id]
	if c == nil {
		c = &cycle{on: s.rng.Float64() < 0.5}
		s.duty[id] = c
	}
	if !now.Before(c.until) {
		c.on = !c.on
		span := offMin
		if c.on {
			span = onMin
		}
		span *= 0.7 + s.rng.Float64()*0.6
		c.until = now.Add(time.Duration(span * float64(time.Minute)))
	}
	return c.on
}

func (s *Site) burst(id string, now time.Time, everyMin, lenMin float64) bool {
	if now.Before(s.burstUntil[id]) {
		return true
	}
	if s.nextBurst[id].IsZero() {
		s.nextBurst[id] = now.Add(time.Duration(s.rng.ExpFloat64() * everyMin * float64(time.Minute)))
	}
	if !now.Before(s.nextBurst[id]) {
		s.burstUntil[id] = now.Add(time.Duration(lenMin * (0.5 + s.rng.Float64()) * float64(time.Minute)))
		s.nextBurst[id] = s.burstUntil[id].Add(time.Duration(s.rng.ExpFloat64() * everyMin * float64(time.Minute)))
		return true
	}
	return false
}

func (s *Site) jitter(w, pct float64) float64 {
	return w * (1 + (s.rng.Float64()*2-1)*pct)
}

func between(now time.Time, from, to float64) bool {
	h := float64(now.Hour()) + float64(now.Minute())/60
	if from <= to {
		return h >= from && h < to
	}
	return h >= from || h < to
}

func (s *Site) Demand(l config.Load, now time.Time) float64 {
	id := strings.ToLower(l.ID + " " + l.Name)
	r := l.RatedW
	switch {
	case strings.Contains(id, "freezer"):
		if s.thermostat(l.ID, now, 14, 22) {
			return s.jitter(r*0.85, 0.06)
		}
		return s.jitter(3, 0.2)
	case strings.Contains(id, "fridge"):
		if s.thermostat(l.ID, now, 12, 18) {
			return s.jitter(r*0.8, 0.06)
		}
		return s.jitter(4, 0.2)
	case strings.HasPrefix(l.ID, "ac") || strings.Contains(id, " ac"):
		if between(now, 13, 17) || between(now, 21, 6.5) {
			if s.thermostat(l.ID, now, 22, 9) {
				return s.jitter(r*0.92, 0.05)
			}
			return s.jitter(r*0.12, 0.1)
		}
		return 2
	case strings.Contains(id, "micro"):
		if (between(now, 6.5, 8.5) || between(now, 12, 14) || between(now, 18.5, 21)) && s.burst(l.ID, now, 40, 3) {
			return s.jitter(r, 0.04)
		}
		return 2.5
	case strings.Contains(id, "light"):
		if between(now, 18.75, 23.5) {
			return s.jitter(r*0.9, 0.05)
		}
		if between(now, 5.25, 6.75) {
			return s.jitter(r*0.4, 0.05)
		}
		return s.jitter(r*0.12, 0.1)
	case strings.Contains(id, "tv"):
		if between(now, 19, 23.75) || (now.Weekday() == time.Saturday || now.Weekday() == time.Sunday) && between(now, 10, 15) {
			return s.jitter(r*0.75, 0.08)
		}
		return s.jitter(9, 0.1)
	case strings.Contains(id, "pump"):
		return s.jitter(r*0.95, 0.03)
	case strings.Contains(id, "heater"):
		if s.thermostat(l.ID, now, 18, 7) {
			return s.jitter(r*0.97, 0.02)
		}
		return 1
	case strings.Contains(id, "router"):
		return s.jitter(r*0.85, 0.05)
	default:
		if between(now, 8, 20) && s.burst(l.ID, now, 180, 25) {
			return s.jitter(r*0.9, 0.08)
		}
		return 1.5
	}
}

func Volts(rng *rand.Rand, src rules.Source) float64 {
	switch src {
	case rules.Grid:
		return 205 + rng.Float64()*28
	case rules.Generator:
		return 218 + rng.Float64()*12
	default:
		return 229 + rng.Float64()*2
	}
}

func (s *Site) Rand() *rand.Rand { return s.rng }
