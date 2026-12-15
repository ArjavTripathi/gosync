package readsim

import (
	"math"
	"math/rand/v2"
	"time"

	"fileshare/internal/hlc"
	"fileshare/internal/reading"
)

type Mode int

const (
	ModePhysical Mode = iota
	ModeHLC
	ModeCausal
)

type Strategy struct {
	Name   string
	Mode   Mode
	Policy reading.Policy
}

func Strategies() []Strategy {
	return []Strategy{
		{"LWW, physical clocks", ModePhysical, reading.PolicyLWW},
		{"LWW, HLC", ModeHLC, reading.PolicyLWW},
		{"LWW, HLC + causal base", ModeCausal, reading.PolicyLWW},
		{"Furthest page wins", ModeCausal, reading.PolicyFurthest},
		{"Prompt on conflict", ModeCausal, reading.PolicyPrompt},
	}
}

type Config struct {
	Trials      int
	Sessions    int
	Devices     int
	Offline     float64
	Back        float64
	QuickSwitch float64
	Skew        time.Duration
	Seed        uint64
}

func DefaultConfig() Config {
	return Config{Trials: 300, Sessions: 200, Devices: 3, Offline: 0.2, Back: 0.1, QuickSwitch: 0.3, Skew: 10 * time.Minute, Seed: 1}
}

type Result struct {
	Strategy     string
	Sessions     int
	WrongOpens   int
	PagesOff     int
	Prompts      int
	LostUpdates  int
	Online       int
	OfflineWrong int
	Unreachable  int
	Avoidable    int
}

func (r Result) WrongOpenRate() float64    { return pct(r.WrongOpens, r.Avoidable) }
func (r Result) UnreachableRate() float64  { return pct(r.Unreachable, r.Sessions) }
func (r Result) OfflineWrongRate() float64 { return pct(r.OfflineWrong, r.Sessions-r.Online) }
func (r Result) PromptRate() float64       { return pct(r.Prompts, r.Sessions) }
func (r Result) LostRate() float64         { return pct(r.LostUpdates, r.Online) }
func (r Result) AvgPagesOff() float64 {
	if r.WrongOpens == 0 {
		return 0
	}
	return float64(r.PagesOff) / float64(r.WrongOpens)
}

func pct(a, b int) float64 {
	if b == 0 {
		return 0
	}
	return 100 * float64(a) / float64(b)
}

type session struct {
	at     time.Time
	dev    int
	online bool
	back   int
	read   int
}

type scenario struct {
	skews    []time.Duration
	sessions []session
}

func generate(cfg Config, rng *rand.Rand) scenario {
	sc := scenario{skews: make([]time.Duration, cfg.Devices)}
	for i := range sc.skews {
		if cfg.Skew > 0 {
			sc.skews[i] = time.Duration(rng.Int64N(int64(2*cfg.Skew)+1)) - cfg.Skew
		}
	}
	at := time.Date(2026, 9, 1, 8, 0, 0, 0, time.UTC)
	dev := 0
	for i := 0; i < cfg.Sessions; i++ {
		if rng.Float64() < cfg.QuickSwitch {
			at = at.Add(time.Minute + time.Duration(rng.Int64N(int64(9*time.Minute))))
		} else {
			at = at.Add(time.Hour + time.Duration(rng.ExpFloat64()*float64(5*time.Hour)))
		}
		if cfg.Devices > 1 && rng.Float64() < 0.6 {
			dev = (dev + 1 + rng.IntN(cfg.Devices-1)) % cfg.Devices
		}
		s := session{at: at, dev: dev, online: rng.Float64() >= cfg.Offline, read: 3 + rng.IntN(23)}
		if rng.Float64() < cfg.Back {
			s.back = 5 + rng.IntN(36)
		}
		sc.sessions = append(sc.sessions, s)
		at = at.Add(time.Duration(s.read) * 2 * time.Minute)
	}
	return sc
}

type device struct {
	name     string
	clock    *hlc.Clock
	page     int
	ts       hlc.Timestamp
	lastSeen *hlc.Timestamp
	pending  bool
}

type world struct {
	strat Strategy
	now   time.Time
	cur   *reading.Position
	devs  []*device
}

func (w *world) decide(upd reading.Update) reading.Outcome {
	if w.strat.Mode == ModeCausal {
		return reading.Decide(w.strat.Policy, w.cur, upd)
	}
	if w.cur == nil {
		return reading.Accepted
	}
	switch c := hlc.Compare(upd.Clock, w.cur.Clock); {
	case c == 0:
		return reading.Duplicate
	case c > 0:
		return reading.Accepted
	}
	return reading.Kept
}

func (w *world) write(d *device) (reading.Outcome, *reading.Position) {
	upd := reading.Update{Position: reading.Position{Path: "book.pdf", Page: d.page, Device: d.name, Clock: d.ts}}
	if w.strat.Mode == ModeCausal && d.lastSeen != nil {
		b := *d.lastSeen
		upd.Base = &b
	}
	out := w.decide(upd)
	if out == reading.Accepted {
		p := upd.Position
		w.cur = &p
	}
	return out, w.cur
}

func (w *world) observe(d *device, ts hlc.Timestamp) {
	if w.strat.Mode != ModePhysical {
		d.clock.Update(ts)
	}
}

func (w *world) adopt(d *device, p *reading.Position) {
	d.page = p.Page
	d.ts = p.Clock
	t := p.Clock
	d.lastSeen = &t
	d.pending = false
}

func (w *world) flush(d *device) *reading.Position {
	out, cur := w.write(d)
	if cur != nil {
		w.observe(d, cur.Clock)
	}
	switch out {
	case reading.Accepted, reading.Duplicate:
		t := d.ts
		d.lastSeen = &t
		d.pending = false
	case reading.Kept:
		w.adopt(d, cur)
	case reading.Conflict:
		t := cur.Clock
		d.lastSeen = &t
		d.pending = false
		return cur
	}
	return nil
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

func replay(strat Strategy, sc scenario, res *Result) {
	w := &world{strat: strat}
	for i, skew := range sc.skews {
		skew := skew
		w.devs = append(w.devs, &device{
			name:  string(rune('A' + i)),
			clock: hlc.NewClock(string(rune('A'+i)), func() time.Time { return w.now.Add(skew) }),
			page:  1,
		})
	}
	for _, d := range w.devs {
		d.clock.MaxDrift = 0
	}
	truth := 1
	lastOnline, lastDev := true, -1
	for _, s := range sc.sessions {
		w.now = s.at
		d := w.devs[s.dev]
		res.Sessions++
		var prompt *reading.Position
		if s.online {
			if d.pending {
				prompt = w.flush(d)
			}
			if w.cur != nil && prompt == nil {
				w.observe(d, w.cur.Clock)
				seen := d.lastSeen != nil && hlc.Compare(*d.lastSeen, w.cur.Clock) == 0
				if !seen && !d.pending && hlc.Compare(d.ts, w.cur.Clock) != 0 {
					w.adopt(d, w.cur)
				} else {
					t := w.cur.Clock
					d.lastSeen = &t
				}
			}
		}
		reachable := lastOnline || s.dev == lastDev
		if s.online && reachable {
			res.Avoidable++
		}
		if prompt != nil {
			res.Prompts++
			switch truth {
			case prompt.Page:
				w.adopt(d, prompt)
			case d.page:
			default:
				if reachable {
					res.WrongOpens++
					res.PagesOff += abs(d.page - truth)
				} else {
					res.Unreachable++
				}
			}
		} else if d.page != truth {
			switch {
			case !s.online:
				res.OfflineWrong++
			case !reachable:
				res.Unreachable++
			default:
				res.WrongOpens++
				res.PagesOff += abs(d.page - truth)
			}
		}

		start := max(1, truth-s.back)
		end := start + s.read
		w.now = s.at.Add(time.Duration(s.read) * 2 * time.Minute)
		d.page = end
		d.ts = d.clock.Now()
		d.pending = true
		truth = end
		lastOnline, lastDev = s.online, s.dev
		if s.online {
			res.Online++
			if c := w.flush(d); c != nil {
				res.Prompts++
				d.page = end
				d.ts = d.clock.Now()
				d.pending = true
				w.flush(d)
			}
			if w.cur == nil || w.cur.Page != truth {
				res.LostUpdates++
			}
		}
	}
}

func Run(cfg Config) []Result {
	strats := Strategies()
	results := make([]Result, len(strats))
	for i, s := range strats {
		results[i].Strategy = s.Name
	}
	rng := rand.New(rand.NewPCG(cfg.Seed, cfg.Seed^0x9e3779b97f4a7c15))
	for t := 0; t < cfg.Trials; t++ {
		sc := generate(cfg, rng)
		for i, s := range strats {
			replay(s, sc, &results[i])
		}
	}
	return results
}

func Round(v float64) float64 {
	return math.Round(v*10) / 10
}
