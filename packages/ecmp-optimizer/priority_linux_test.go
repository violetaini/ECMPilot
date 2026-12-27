// SPDX-License-Identifier: GPL-3.0-only

package main

import (
	"testing"
	"time"
)

func TestPressureBudget(t *testing.T) {
	const now = int64(10000)
	for _, tc := range []struct{ flows, seeds, want int }{
		{50, 40, 32}, {12, 40, 16}, {50, 20, 19}, {50, 6, 5},
	} {
		d := newDaemon(config{floor: 64, burst: true, mode: "live"}, link{}, now-600)
		d.active, d.cold, d.stock.Target = true, false, 256
		d.minute[0] = minuteCount{At: now, Count: tc.flows}
		for i := 0; i < tc.seeds; i++ {
			d.ports[i] = quality{at: now - 150}
			d.rank.waiting = append(d.rank.waiting, lowPort+i)
		}
		d.ports[0].hold = now + cooldown
		_, fresh := d.candidates(now)
		d.schedule(now, nil, fresh, 3)
		counts := map[string]int{}
		used := map[int]bool{}
		for _, j := range d.queue {
			if used[j.Port] || j.Port == lowPort {
				t.Fatal("duplicate or cooling", j)
			}
			used[j.Port] = true
			counts[j.Kind]++
		}
		if len(d.queue) > 128 || counts[control] != 16 || counts[recheck] != tc.want || counts[explore] != min(96, 112-tc.want) || len(d.rank.waiting) != tc.seeds-tc.want {
			t.Fatal(tc, counts, len(d.rank.waiting))
		}
	}
}

func TestPriorityRotation(t *testing.T) {
	now := time.Unix(10000, 0)
	var ds []*daemon
	for i := 0; i < 6; i++ {
		d := newDaemon(config{floor: 64, burst: true, mode: "live"}, link{}, now.Unix())
		d.cfg.address, d.cfg.port = "127.0.0.1", -1 // invalid port: no network I/O
		d.active, d.cold, d.stock.Target = true, false, 256
		if i >= 4 {
			d.minute[0] = minuteCount{At: now.Unix(), Count: 60}
		}
		d.round = newSamples()
		for j := 0; j < 50; j++ {
			d.queue = append(d.queue, job{lowPort + j, explore})
		}
		ds = append(ds, d)
	}
	s := scheduler{parallel: 8, results: make(chan result, 1)}
	for i := 0; i < 48; i++ {
		s.launch(ds, now)
		if s.starts != uint64(i+1) {
			t.Fatal("missed slot", i)
		}
		r := <-s.results
		if r.err == nil {
			t.Fatal("invalid endpoint")
		}
		r.owner.inflight--
		s.awaiting = nil
		s.inFlight--
		s.launch(ds, now.Add(s.spacing()-time.Millisecond))
		if s.starts != uint64(i+1) {
			t.Fatal("global rate exceeded")
		}
		now = now.Add(s.spacing())
	}
	for i, d := range ds {
		n := 50 - len(d.queue)
		if n == 0 || i < 4 && n >= 10 || i >= 4 && n < 12 {
			t.Fatal("unfair share", i, n)
		}
	}
}

func TestQuietBudget(t *testing.T) {
	const now = int64(10000)
	wave := func(active int, age int64) int {
		d := newDaemon(config{floor: 64, burst: true, mode: "live"}, link{}, now-600)
		d.active, d.cold, d.established = true, false, active
		for i := 0; i < 42; i++ {
			d.slots = append(d.slots, lowPort+i)
			d.reserved[lowPort+i] = true
			d.ports[i] = quality{at: now - age, ms: 1}
		}
		spare, fresh := d.candidates(now)
		d.schedule(now, spare, fresh, d.available())
		return len(d.queue)
	}
	quiet, active, old := wave(0, 300), wave(1, 300), wave(0, ttl-100)
	if quiet < 8 || quiet >= active || old < active {
		t.Fatal(quiet, active, old)
	}
}
