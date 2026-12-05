package config

import (
	"fmt"
	"os"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/Asmodeus8/gridnest/hub/internal/rules"
)

type File struct {
	Site struct {
		Name     string             `yaml:"name"`
		Timezone string             `yaml:"timezone"`
		Capacity map[string]float64 `yaml:"capacity"`
		Tariff   float64            `yaml:"tariff"`
		Currency string             `yaml:"currency"`
	} `yaml:"site"`
	Policy struct {
		ShedAt         float64  `yaml:"shed_at"`
		RestoreAt      float64  `yaml:"restore_at"`
		RestoreHold    string   `yaml:"restore_hold"`
		SOCShedHeavy   float64  `yaml:"soc_shed_heavy"`
		SOCShedComfort float64  `yaml:"soc_shed_comfort"`
		SOCHysteresis  float64  `yaml:"soc_hysteresis"`
		NoHeavyOn      []string `yaml:"no_heavy_on"`
	} `yaml:"policy"`
	MQTT struct {
		Listen string            `yaml:"listen"`
		Users  map[string]string `yaml:"users"`
	} `yaml:"mqtt"`
	HTTP struct {
		Listen   string `yaml:"listen"`
		User     string `yaml:"user"`
		Password string `yaml:"password"`
	} `yaml:"http"`
	SourceNode string `yaml:"source_node"`
	Retention  int    `yaml:"retention_days"`
	Loads      []struct {
		ID       string  `yaml:"id"`
		Name     string  `yaml:"name"`
		Node     string  `yaml:"node"`
		Channel  int     `yaml:"channel"`
		Priority string  `yaml:"priority"`
		RatedW   float64 `yaml:"rated_w"`
		Failsafe bool    `yaml:"failsafe"`
		TripW    float64 `yaml:"trip_w"`
		Schedule []struct {
			Days []string `yaml:"days"`
			On   string   `yaml:"on"`
			Off  string   `yaml:"off"`
		} `yaml:"schedule"`
	} `yaml:"loads"`
}

type Load struct {
	rules.Load
	Name     string
	Node     string
	Channel  int
	Failsafe bool
	TripW    float64
}

type Config struct {
	SiteName   string
	Location   *time.Location
	Tariff     float64
	Currency   string
	Policy     rules.Policy
	MQTTListen string
	MQTTUsers  map[string]string
	HTTPListen string
	HTTPUser   string
	HTTPPass   string
	SourceNode string
	Retention  int
	Loads      []Load
}

var days = map[string]time.Weekday{
	"sun": time.Sunday, "mon": time.Monday, "tue": time.Tuesday, "wed": time.Wednesday,
	"thu": time.Thursday, "fri": time.Friday, "sat": time.Saturday,
}

func Read(path string) (*Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Parse(raw)
}

func Parse(raw []byte) (*Config, error) {
	var f File
	if err := yaml.Unmarshal(raw, &f); err != nil {
		return nil, err
	}
	c := &Config{
		SiteName:   f.Site.Name,
		Tariff:     f.Site.Tariff,
		Currency:   f.Site.Currency,
		MQTTListen: or(f.MQTT.Listen, ":1883"),
		MQTTUsers:  f.MQTT.Users,
		HTTPListen: or(f.HTTP.Listen, ":8080"),
		HTTPUser:   f.HTTP.User,
		HTTPPass:   f.HTTP.Password,
		SourceNode: f.SourceNode,
		Retention:  f.Retention,
	}
	if c.SiteName == "" {
		c.SiteName = "Home"
	}
	if c.Retention <= 0 {
		c.Retention = 90
	}
	loc, err := time.LoadLocation(or(f.Site.Timezone, "Africa/Lagos"))
	if err != nil {
		return nil, fmt.Errorf("timezone: %w", err)
	}
	c.Location = loc

	hold := 2 * time.Minute
	if f.Policy.RestoreHold != "" {
		if hold, err = time.ParseDuration(f.Policy.RestoreHold); err != nil {
			return nil, fmt.Errorf("policy.restore_hold: %w", err)
		}
	}
	c.Policy = rules.Policy{
		Capacity:       map[rules.Source]float64{},
		ShedAt:         orf(f.Policy.ShedAt, 0.9),
		RestoreAt:      orf(f.Policy.RestoreAt, 0.75),
		RestoreHold:    hold,
		SOCShedHeavy:   orf(f.Policy.SOCShedHeavy, 60),
		SOCShedComfort: orf(f.Policy.SOCShedComfort, 35),
		SOCHysteresis:  orf(f.Policy.SOCHysteresis, 5),
	}
	if c.Policy.RestoreAt >= c.Policy.ShedAt {
		return nil, fmt.Errorf("policy.restore_at must be below shed_at")
	}
	for k, v := range f.Site.Capacity {
		c.Policy.Capacity[rules.Source(k)] = v
	}
	for _, s := range f.Policy.NoHeavyOn {
		c.Policy.NoHeavyOn = append(c.Policy.NoHeavyOn, rules.Source(s))
	}

	seen := map[string]bool{}
	slots := map[string]bool{}
	for i, l := range f.Loads {
		if l.ID == "" || l.Node == "" {
			return nil, fmt.Errorf("loads[%d]: id and node are required", i)
		}
		if seen[l.ID] {
			return nil, fmt.Errorf("loads[%d]: duplicate id %q", i, l.ID)
		}
		seen[l.ID] = true
		slot := fmt.Sprintf("%s/%d", l.Node, l.Channel)
		if slots[slot] {
			return nil, fmt.Errorf("loads[%d]: %s already has a load", i, slot)
		}
		slots[slot] = true
		if l.Channel < 0 || l.Channel > 7 {
			return nil, fmt.Errorf("loads[%d]: channel must be 0-7", i)
		}
		ld := Load{
			Load:     rules.Load{ID: l.ID, Priority: rules.ParsePriority(l.Priority), RatedW: l.RatedW},
			Name:     or(l.Name, l.ID),
			Node:     l.Node,
			Channel:  l.Channel,
			Failsafe: l.Failsafe || rules.ParsePriority(l.Priority) == rules.Essential,
			TripW:    l.TripW,
		}
		for j, s := range l.Schedule {
			on, ok1 := rules.ParseClock(s.On)
			off, ok2 := rules.ParseClock(s.Off)
			if !ok1 || !ok2 {
				return nil, fmt.Errorf("loads[%d].schedule[%d]: times must be HH:MM", i, j)
			}
			w := rules.Window{On: on, Off: off}
			for _, d := range s.Days {
				wd, ok := days[d]
				if !ok {
					return nil, fmt.Errorf("loads[%d].schedule[%d]: unknown day %q", i, j, d)
				}
				w.Days = append(w.Days, wd)
			}
			ld.Schedule = append(ld.Schedule, w)
		}
		c.Loads = append(c.Loads, ld)
	}
	return c, nil
}

func (c *Config) RuleLoads() []rules.Load {
	out := make([]rules.Load, len(c.Loads))
	for i, l := range c.Loads {
		out[i] = l.Load
	}
	return out
}

func (c *Config) Nodes() []string {
	var out []string
	seen := map[string]bool{}
	for _, l := range c.Loads {
		if !seen[l.Node] {
			seen[l.Node] = true
			out = append(out, l.Node)
		}
	}
	if c.SourceNode != "" && !seen[c.SourceNode] {
		out = append(out, c.SourceNode)
	}
	return out
}

func or(a, b string) string {
	if a == "" {
		return b
	}
	return a
}

func orf(a, b float64) float64 {
	if a == 0 {
		return b
	}
	return a
}
