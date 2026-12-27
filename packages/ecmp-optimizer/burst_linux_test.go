// SPDX-License-Identifier: GPL-3.0-only
package main

import (
	"testing"
	"time"
)

func TestBurstDefaults(t *testing.T) {
	const raw = `ecmp_optimizer.main=service
ecmp_optimizer.main.enabled='1'
ecmp_optimizer.main.stock='64'
ecmp_optimizer.demo=target
ecmp_optimizer.demo.wan='wan'
ecmp_optimizer.demo.device='test0'
ecmp_optimizer.demo.address='192.0.2.1'
ecmp_optimizer.demo.port='50143'
`
	for _, value := range []string{"", "128", "256", "512"} {
		cfg, err := parseConfig(raw + "ecmp_optimizer.demo.stock_ceiling='" + value + "'")
		if value == "512" {
			if err == nil {
				t.Fatal("unsupported ceiling accepted")
			}
			continue
		}
		if err != nil || cfg.targets[0].burst != (value != "128") {
			t.Fatal(value, err)
		}
	}
	// A new live target needs neither a label nor an explicit option.
	cfg, err := parseConfig(raw + uciTarget("anchored", "203.0.113.10", "443", "198.51.100.7:40082"))
	if err != nil || len(cfg.targets) != 2 || !cfg.targets[0].burst || cfg.targets[1].burst {
		t.Fatal("implicit ceiling", err)
	}
	d := newDaemon(cfg.targets[0], link{}, 10000)
	if d.stock.Target != 64 || d.stock.ceiling() != 256 {
		t.Fatal(d.stock)
	}
	for _, mode := range []string{"observe", "pilot"} {
		cfg, err := parseConfig(raw + "ecmp_optimizer.demo.stock_ceiling='256'\necmp_optimizer.demo.mode='" + mode + "'")
		if err != nil || cfg.targets[0].burst {
			t.Fatal(mode, err)
		}
	}
}

func TestQuietTiers(t *testing.T) {
	for _, floor := range []int{32, 64, 128} {
		s := stock{Floor: floor, Target: 256, burst: true}
		s.forecast(10000, 0, false)
		s.forecast(11800, 0, false)
		if s.Target != 128 {
			t.Fatal("first step", s)
		}
		s.forecast(13599, 12, false)
		if s.Target != 128 {
			t.Fatal("early shrink", s)
		}
		s.forecast(13600, 12, false)
		if s.Target != max(floor, 64) {
			t.Fatal("second step", s)
		}
		s.forecast(13601, 80, false)
		if s.Target != 256 {
			t.Fatal("forecast after shrink", s)
		}
		s.configure(config{floor: floor, burst: false})
		if s.Target != 128 || s.ceiling() != 128 {
			t.Fatal("explicit cap", s)
		}
	}
}

func TestBurstAdaptive(t *testing.T) {
	c := config{floor: 64, burst: true, mode: "live"}
	d := newDaemon(c, link{}, 10000)
	s := &d.stock
	s.warm(counts{"empty": 12, "issued": 1000})
	if s.Target != 64 || s.ceiling() != 256 {
		t.Fatal("ceiling treated as floor")
	}
	s.warm(counts{"empty": 200, "issued": 5000})
	if s.Target != 64 {
		t.Fatal("minor shortage triggered large queue")
	}
	s.warm(counts{"empty": 200, "issued": 1000})
	if s.Target != 256 {
		t.Fatal("missed busy target")
	}
	for i := int64(10000); i < 12000; i += 150 {
		s.demand(i, 0, true, true)
		if s.Target != 256 {
			t.Fatal("cap", s.Target)
		}
	}
	s.forecast(12000, 12, false)
	s.forecast(13799, 12, false)
	if s.Target != 256 {
		t.Fatal("shrank early")
	}
	s.forecast(13800, 13, false)
	s.forecast(13801, 0, false)
	s.forecast(15601, 0, false)
	if s.Target != 128 {
		t.Fatal("quiet interval", s.Target)
	}
	s.forecast(15602, 61, false)
	if s.Target != 128 {
		t.Fatal("expanded early")
	}
	s.forecast(15603, 62, false)
	if s.Target != 256 {
		t.Fatal("forecast")
	}
	s.Target = 128
	s.forecast(15604, 1, true)
	if s.Target != 256 {
		t.Fatal("did not recover on miss")
	}
	c.burst = false
	s.configure(c)
	for i := int64(16000); i < 18000; i += 150 {
		s.demand(i, 0, true, true)
		if s.Target != 128 {
			t.Fatal("ordinary cap", s.Target)
		}
	}
}

func TestBurstForecastRefill(t *testing.T) {
	const now = int64(10000)
	for _, tc := range []struct {
		burst       bool
		flows, free int
		want        bool
	}{
		{true, 50, 224, true}, {true, 5, 224, false}, {true, 0, 180, true},
		{true, 180, 256, false}, {false, 180, 110, false},
	} {
		d := newDaemon(config{floor: 128, burst: tc.burst, mode: "live"}, link{}, now)
		d.stock.warm(counts{"empty": 256})
		d.cold, d.active, d.next = false, true, now+interval
		d.minute[0] = minuteCount{At: now, Count: tc.flows}
		_, fresh := d.candidates(now)
		d.earliest = now + 1
		d.schedule(now, nil, fresh, tc.free)
		if len(d.queue) != 0 {
			t.Fatal("cooldown ignored")
		}
		d.schedule(now+1, nil, fresh, tc.free)
		if (len(d.queue) > 0) != tc.want || len(d.queue) > 128 {
			t.Fatal(tc, len(d.queue))
		}
	}
}

func TestBurstMapAndCooldown(t *testing.T) {
	const now = int64(10000)
	d := newDaemon(config{name: "demo", floor: 64, burst: true, mode: "live"}, link{}, now)
	d.stock.warm(counts{"empty": 256})
	for i := 0; i < 320; i++ {
		d.ports[i] = quality{at: now - 200, ms: 1}
	}
	publish := func(at int64, cursor int) {
		t.Helper()
		if err := d.reconcile(at, nil, cursor); err != nil {
			t.Fatal(err)
		}
		spare, _ := d.candidates(at)
		if _, err := d.publish(at, d.inventoryGoal(), spare, true); err != nil {
			t.Fatal(err)
		}
		seen := map[int]bool{}
		for _, p := range d.slots[d.head:] {
			if seen[p] || d.ports[p-lowPort].hold > at {
				t.Fatal("duplicate or cooling", p)
			}
			seen[p] = true
		}
		if len(d.slots) > maxSlots || len(seen) != len(d.reserved) {
			t.Fatal("map limit or leak")
		}
	}
	publish(now, 0)
	if d.available() != 256 {
		t.Fatal(d.available())
	}
	publish(now+4, 200)
	if d.available() != 120 {
		t.Fatal(d.available())
	}
	publish(now+4+cooldown-1, 200)
	if d.available() != 120 {
		t.Fatal("early reuse")
	}
	publish(now+4+cooldown, 200)
	if d.available() != 256 {
		t.Fatal("no reuse")
	}
	d.stock.Target = 128
	publish(now+5+cooldown, 200)
	if d.available() != 256 {
		t.Fatal("live tail discarded")
	}
	publish(now+6+cooldown, 340)
	if d.available() != 128 {
		t.Fatal("did not drain", d.available())
	}
}

// Isolate the queue limit from path quality. Each fixture has enough
// independently qualified candidates for a single burst between ticks.
func TestBurstComparison(t *testing.T) {
	for _, expanded := range []bool{false, true} {
		d := newDaemon(config{name: "demo", floor: 128, burst: expanded, mode: "live"}, link{}, 10000)
		d.stock.warm(counts{"empty": 256})
		for i := 0; i < 300; i++ {
			d.ports[i] = quality{at: 9800, ms: 1}
		}
		d.cold, d.next = false, 11000
		if _, err := d.update(10000, mapping{}, counters{}, ""); err != nil {
			t.Fatal(err)
		}
		misses := max(0, 200-d.contiguous())
		t.Log("target", d.stock.Target, "connections", 200, "fallback", misses)
		if expanded && misses != 0 || !expanded && misses != 72 {
			t.Fatal("unexpected fallbacks", misses)
		}
	}
}

// Exercise the real percentile scoring, cooldown and next-round gates for
// one synthetic hour. Fixed successful replies and no competing clients
// isolate whether the refill pipeline can ever publish all 256 entries.
func TestBurstSupplyReplay(t *testing.T) {
	const start int64 = 100000
	d := newDaemon(config{name: "demo", floor: 64, burst: true, mode: "live", strategy: "percentile"}, link{}, start)
	d.stock.warm(counts{"empty": 256})
	first, maxReady := int64(0), 0
	for dt := int64(0); dt <= 3600; dt += 4 {
		now := start + dt
		d.minute[0] = minuteCount{At: now, Count: 80}
		if _, err := d.update(now, mapping{}, counters{}, ""); err != nil {
			t.Fatal(err)
		}
		if d.available() > maxReady {
			maxReady = d.available()
		}
		seen := map[int]bool{}
		for _, p := range d.slots[d.head:] {
			if p == 0 {
				continue
			}
			q := d.ports[p-lowPort]
			if seen[p] || !q.good(now) || q.hold > now || !d.reserved[p] {
				t.Fatal("ineligible", p)
			}
			seen[p] = true
		}
		if d.contiguous() == 256 && first == 0 {
			first = dt
		}
		// Up to fifteen probes per four-second tick in this fixture.
		n := min(len(d.queue), 15)
		if n == 0 {
			continue
		}
		for _, j := range d.queue[:n] {
			if seen[j.Port] || !d.reserved[j.Port] {
				t.Fatal("probe overlap")
			}
			if j.Kind == explore && d.cold {
				d.initial++
			}
			d.pending[j.Port] = &attempt{job: j, syn: segment{at: time.Unix(now, 0)}, ms: 42, done: true, success: true}
			d.mark(j.Port, now+cooldown)
		}
		d.queue = d.queue[n:]
		d.inflight = n
		if err := d.finish(time.Unix(now, 0)); err != nil {
			t.Fatal(err)
		}
	}
	t.Log("first full at seconds", first, "maximum", maxReady, "rechecked", d.checked)
	if first == 0 || maxReady != 256 || d.checked < 256 || d.conflicts != 0 {
		t.Fatal("insufficient supply")
	}
}
