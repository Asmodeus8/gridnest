package rules

import (
	"sort"
	"strconv"
	"strings"
	"time"
)

type Priority int

const (
	Essential Priority = iota
	Comfort
	Heavy
)

func (p Priority) String() string {
	switch p {
	case Essential:
		return "essential"
	case Comfort:
		return "comfort"
	default:
		return "heavy"
	}
}

func ParsePriority(s string) Priority {
	switch strings.ToLower(s) {
	case "essential":
		return Essential
	case "comfort":
		return Comfort
	default:
		return Heavy
	}
}

type Source string

const (
	Grid      Source = "grid"
	Generator Source = "generator"
	Inverter  Source = "inverter"
	Unknown   Source = "unknown"
)

type Window struct {
	Days []time.Weekday
	On   int
	Off  int
}

func ParseClock(s string) (int, bool) {
	h, m, ok := strings.Cut(s, ":")
	if !ok {
		return 0, false
	}
	hh, err1 := strconv.Atoi(h)
	mm, err2 := strconv.Atoi(m)
	if err1 != nil || err2 != nil || hh < 0 || hh > 24 || mm < 0 || mm > 59 || (hh == 24 && mm != 0) {
		return 0, false
	}
	return hh*60 + mm, true
}

func (w Window) Contains(t time.Time) bool {
	minute := t.Hour()*60 + t.Minute()
	day := t.Weekday()
	if w.On <= w.Off {
		return w.dayMatches(day) && minute >= w.On && minute < w.Off
	}
	if minute >= w.On {
		return w.dayMatches(day)
	}
	if minute < w.Off {
		return w.dayMatches((day + 6) % 7)
	}
	return false
}

func (w Window) dayMatches(d time.Weekday) bool {
	if len(w.Days) == 0 {
		return true
	}
	for _, x := range w.Days {
		if x == d {
			return true
		}
	}
	return false
}

type Load struct {
	ID       string
	Priority Priority
	RatedW   float64
	Schedule []Window
}

type Override struct {
	On    bool
	Until time.Time
}

type LoadState struct {
	PowerW    float64
	Relay     bool
	Online    bool
	Override  *Override
	Shed      bool
	ShedWhy   string
	ShedSince time.Time
}

type Site struct {
	Source Source
	SOC    float64
	HasSOC bool
}

type Policy struct {
	Capacity       map[Source]float64
	ShedAt         float64
	RestoreAt      float64
	RestoreHold    time.Duration
	SOCShedHeavy   float64
	SOCShedComfort float64
	SOCHysteresis  float64
	NoHeavyOn      []Source
}

type Decision struct {
	On     bool
	Reason string
	Shed   bool
}

const (
	ReasonDefault   = "default"
	ReasonSchedule  = "schedule"
	ReasonOverride  = "override"
	ShedOverload    = "overload"
	ShedBattery     = "battery"
	ShedSource      = "source"
	ReasonOffWindow = "off-window"
)

func Evaluate(now time.Time, site Site, loads []Load, states map[string]LoadState, p Policy) map[string]Decision {
	out := make(map[string]Decision, len(loads))
	wanted := make(map[string]bool, len(loads))
	why := make(map[string]string, len(loads))
	overridden := make(map[string]bool, len(loads))

	for _, l := range loads {
		st := states[l.ID]
		on, reason := true, ReasonDefault
		if len(l.Schedule) > 0 {
			on, reason = false, ReasonOffWindow
			for _, w := range l.Schedule {
				if w.Contains(now) {
					on, reason = true, ReasonSchedule
					break
				}
			}
		}
		if st.Override != nil && now.Before(st.Override.Until) {
			on, reason = st.Override.On, ReasonOverride
			overridden[l.ID] = true
		}
		wanted[l.ID] = on
		why[l.ID] = reason
	}

	policyShed := func(l Load) string {
		if l.Priority == Essential || overridden[l.ID] {
			return ""
		}
		if l.Priority == Heavy {
			for _, s := range p.NoHeavyOn {
				if s == site.Source {
					return ShedSource
				}
			}
		}
		if site.Source == Inverter && site.HasSOC {
			limit := p.SOCShedComfort
			if l.Priority == Heavy {
				limit = p.SOCShedHeavy
			}
			st := states[l.ID]
			if st.Shed && st.ShedWhy == ShedBattery {
				limit += p.SOCHysteresis
			}
			if site.SOC < limit {
				return ShedBattery
			}
		}
		return ""
	}

	shed := make(map[string]string, len(loads))
	for _, l := range loads {
		if !wanted[l.ID] {
			continue
		}
		if r := policyShed(l); r != "" {
			shed[l.ID] = r
		}
	}

	capacity := p.Capacity[site.Source]
	total := 0.0
	for _, l := range loads {
		st := states[l.ID]
		if st.Relay {
			total += st.PowerW
		}
	}

	if capacity > 0 {
		for _, l := range loads {
			st := states[l.ID]
			if _, ok := shed[l.ID]; ok || !wanted[l.ID] || !st.Shed || st.ShedWhy != ShedOverload {
				continue
			}
			held := now.Sub(st.ShedSince) < p.RestoreHold
			if held || total+l.RatedW > capacity*p.RestoreAt {
				shed[l.ID] = ShedOverload
				continue
			}
			total += l.RatedW
		}

		if total > capacity*p.ShedAt {
			candidates := make([]Load, 0, len(loads))
			for _, l := range loads {
				st := states[l.ID]
				if l.Priority == Essential || !st.Relay || st.PowerW <= 0 {
					continue
				}
				if _, ok := shed[l.ID]; ok {
					continue
				}
				candidates = append(candidates, l)
			}
			sort.SliceStable(candidates, func(i, j int) bool {
				a, b := candidates[i], candidates[j]
				if a.Priority != b.Priority {
					return a.Priority > b.Priority
				}
				return states[a.ID].PowerW > states[b.ID].PowerW
			})
			for _, l := range candidates {
				if total <= capacity*p.ShedAt {
					break
				}
				shed[l.ID] = ShedOverload
				total -= states[l.ID].PowerW
			}
		}
	}

	for _, l := range loads {
		if r, ok := shed[l.ID]; ok {
			out[l.ID] = Decision{On: false, Reason: r, Shed: true}
			continue
		}
		out[l.ID] = Decision{On: wanted[l.ID], Reason: why[l.ID]}
	}
	return out
}
