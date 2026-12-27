// SPDX-License-Identifier: GPL-3.0-only

package main

import (
	"math"
	"slices"
)

const (
	lowPort  = 61000
	lastPort = 65535
	refresh  = 45 * 60
	ttl      = 60 * 60
	interval = 15 * 60
	cooldown = 125
)

// Only unsolicited-by-quality samples (fresh ports and random controls)
// define the two bands. A few tail outliers are not a separate band.
func boundary(data []float64) float64 {
	if len(data) < 16 {
		return 0
	}
	v := slices.Clone(data)
	slices.Sort(v)
	n := len(v)
	gap, cut := 0.0, 0.0
	for i := max(4, n/6); i <= n-max(4, n/6); i++ {
		d := v[i] - v[i-1]
		if d > gap {
			gap = d
			cut = (v[i] + v[i-1]) / 2
		}
	}
	if gap < math.Max(1, 0.3*(v[n*3/4]-v[n/4])) {
		return 0
	}
	lo, hi := bandCenters(v, cut)
	if hi-lo < 1 || gap < (hi-lo)*0.28 {
		return 0
	}
	return cut
}

func bandCenters(data []float64, cut float64) (float64, float64) {
	v := slices.Clone(data)
	slices.Sort(v)
	first, _ := slices.BinarySearch(v, cut)
	return v[first/2], v[(first+len(v))/2]
}

type sample struct {
	Attempted, Connected, Retransmit, Timeout, Lost, BindError, Failed int
	RTT                                                                []float64 `json:"-"`
}

func (s *sample) record(ms float64) {
	if len(s.RTT) == 256 {
		s.RTT = s.RTT[1:]
	}
	s.RTT = append(s.RTT, ms)
}

type report struct {
	Attempted, Connected, Retransmit, Timeout, Lost, BindError, Failed, Valid, Low int
	Mean, Median, P95, Jitter                                                      float64
}

func round(v float64) float64 { return math.Round(v*1000) / 1000 }
func (s sample) stats(cut float64) report {
	v := slices.Clone(s.RTT)
	n := len(v)
	r := report{Attempted: s.Attempted, Connected: s.Connected, Retransmit: s.Retransmit, Timeout: s.Timeout, Lost: s.Lost, BindError: s.BindError, Failed: s.Failed, Valid: n}
	if n == 0 {
		return r
	}
	slices.Sort(v)
	for _, x := range v {
		if x <= cut {
			r.Low++
		}
		r.Mean += x
	}
	mean := r.Mean / float64(n)
	for _, x := range v {
		r.Jitter += (x - mean) * (x - mean)
	}
	r.Jitter = round(math.Sqrt(r.Jitter / float64(n)))
	r.Mean = round(mean)
	r.Median = round((v[(n-1)/2] + v[n/2]) / 2)
	r.P95 = round(v[(n*95-1)/100])
	return r
}

type quality struct {
	at, hold int64
	ms       float64
}

// Only a qualified measurement can write ms. Later changes to the
// cutoff cannot promote a rejected observation or renew an old one.
func (q quality) good(now int64) bool {
	return q.ms > 0 && q.at > now-ttl
}

type stock struct {
	Target              int
	Floor               int
	Pressure            int
	LastChange, Surplus int64
	lastDemand          int64
	burst               bool
	quietSince          int64
}

// Burst mode belongs to the current target configuration, never the snapshot.
func (s *stock) ceiling() int {
	if s.burst {
		return 256
	}
	return 128
}

func (s *stock) configure(c config) {
	if c.burst != s.burst {
		s.burst = c.burst
		s.Pressure, s.Surplus, s.quietSince = 0, 0, 0
	}
	s.Floor = c.floor
	s.Target = min(s.ceiling(), max(s.Target, c.floor))
}

// The ceiling does not allocate ports. Pre-warm large queues only
// with evidence of material shortages on this exact path today.
func (s *stock) warm(c counts) {
	if s.burst && c["empty"] >= 128 && c["empty"]*9 >= c["issued"] {
		s.Target = s.ceiling()
	}
}

// Estimate new flows over one cooldown. A real miss also warrants the
// larger queue. Retire excess reservations by consumption, never by
// deleting live keys underneath the kernel cursor.
func (s *stock) forecast(now int64, minute int, miss bool) {
	if miss || minute*cooldown >= 128*60 {
		s.Target = s.ceiling()
		s.Pressure, s.Surplus, s.quietSince = 0, 0, 0
	} else if minute > 12 || s.Target <= max(s.Floor, 64) {
		s.quietSince = 0
	} else if s.quietSince == 0 {
		s.quietSince = now
	} else if now-s.quietSince >= 2*interval {
		// Drain one tier per quiet half hour. Keep a configured floor,
		// and leave the optional 64 -> 32 step to the daily policy.
		s.Target = max(s.Floor, s.Target/2)
		s.Pressure, s.Surplus, s.quietSince = 0, now, now
		s.LastChange = now
	}
}

// A maintenance round can put much of the inventory in cooldown. Only
// count a second shortage after fresh demand or a confirmed kernel miss.
func (s *stock) demand(now int64, free int, issued, miss bool) {
	if issued {
		s.lastDemand = now
	}
	if !miss && free < s.Target/2 && (s.lastDemand <= s.LastChange || now-s.lastDemand > 300) {
		s.Surplus = 0
		return
	}
	s.adjust(now, free, miss)
}

func (s *stock) adjust(now int64, free int, miss bool) {
	if free >= s.Target && !miss {
		if s.Surplus == 0 {
			s.Surplus = now
		}
		if now-s.Surplus >= 86400 {
			s.Target = max(s.Floor, s.Target/2)
			s.Pressure = 0
			s.Surplus = now
		}
		return
	}
	s.Surplus = 0
	if !miss && free >= s.Target/2 {
		return
	}
	if miss && (now-s.LastChange >= cooldown || s.Pressure > 0) {
		s.Target = min(s.ceiling(), s.Target*2)
		s.LastChange = now
		s.Pressure = 0
		return
	}
	if now-s.LastChange < cooldown {
		return
	}
	if now-s.LastChange > 2*interval {
		s.Pressure = 0
	}
	s.LastChange = now
	s.Pressure++
	if s.Pressure >= 2 {
		// Background maintenance can also drain the queue. Reserve the
		// extra tier for misses or the measured flow forecast.
		if s.Target < 128 {
			s.Target = min(s.Target*2, 128)
		}
		s.Pressure = 0
	}
}

type budget struct{ control, recheck, fresh int }

func allowance(free, target int) budget {
	switch {
	case free < target/4:
		return budget{16, 16, 96}
	case free < target:
		return budget{8, 8, 16}
	default:
		return budget{8, 8, 0}
	}
}
