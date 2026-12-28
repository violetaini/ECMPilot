// SPDX-License-Identifier: GPL-3.0-only
package main

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

func TestLocalMapping(t *testing.T) {
	a, b, c := newDaemon(config{}, link{}, 0), newDaemon(config{}, link{}, 0), newDaemon(config{}, link{}, 0)
	a.probes[63000] = 1
	groups := map[int]map[reply]*daemon{567: {{"192.0.2.1", "192.0.2.9"}: a, {"192.0.2.2", "192.0.2.9"}: c}, 568: {{"192.0.2.1", "192.0.2.9"}: b}}
	st := map[*daemon]mapping{}
	for _, d := range []*daemon{a, b, c} {
		st[d] = mapping{busy: map[int]bool{}, closing: map[int]bool{}}
	}
	line := func(ip string, p, src, rep int, flag string) string {
		return fmt.Sprintf("ipv4 2 tcp      6 56 %s src=192.0.2.9 dst=%s sport=%d dport=%d packets=1 bytes=40 src=%s dst=192.0.2.9 sport=%d dport=%d packets=1 bytes=60 [ASSURED] zone=1 id=12345\n", flag, ip, src, p, ip, p, rep)
	}
	data := line("192.0.2.1", 567, 44000, 61000, "ESTABLISHED") + line("192.0.2.1", 568, 44001, 62000, "TIME_WAIT") + line("192.0.2.2", 567, 43000, 65000, "SYN_SENT") + line("192.0.2.1", 567, 63000, 63000, "ESTABLISHED") + line("192.0.2.1", 1234, 44000, 567, "ESTABLISHED") + "ipv4 2 udp 17 30 src=192.0.2.9 dst=192.0.2.1 sport=31 dport=567\n"
	_, err := scanMappings(strings.NewReader(data), true, groups, st, 100)
	if err != nil || len(st[a].busy) != 2 || !st[a].busy[61000] || st[a].active != 1 || len(st[a].connections) != 1 || st[a].connections[0].id != 12345 || st[a].connections[0].Source != "192.0.2.9:44000" || st[a].connections[0].Port != 61000 || !st[a].probeOpen || a.probeTX != 40 || a.probeRX != 60 || !st[b].closing[62000] || !st[c].busy[65000] || len(st[c].closing) != 0 {
		t.Fatal(err, st)
	}
	for _, bad := range []string{"ipv4 2 tcp 6 11 ESTABLISHED", "ipv4 2 tcp 6 11 ESTABLISHED src=x dst=192.0.2.1 sport=1 dport=567 src=x dst=192.0.2.9 sport=567"} {
		if _, err = scanMappings(strings.NewReader(bad), true, groups, st, 100); err == nil {
			t.Fatal("bad mapping accepted")
		}
	}
}
func TestLocalPriority(t *testing.T) {
	e := engine{}
	for i := 0; i < 3; i++ {
		d := newDaemon(config{mode: "live", floor: 32, openClash: i > 0}, link{}, 0)
		d.waitingStart = true
		d.priorDemand = int64(10 - i)
		d.established = i
		e.targets = append(e.targets, d)
	}
	e.limit(8, "")
	for i, j := range []int{2, 1, 0} {
		if e.startNext(time.Unix(int64(500+i*16), 0)) != e.targets[j] {
			t.Fatal(i)
		}
	}
}
func TestLocalSnapshot(t *testing.T) {
	if os.Getenv("CHECK_WAN") != "1" {
		t.Skip()
	}
	cfg, err := loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	var ds []*daemon
	tagged := 0
	for _, c := range cfg.targets {
		w, err := currentLink(c.device)
		if err != nil {
			t.Fatal(err)
		}
		ds = append(ds, newDaemon(c, w, 0))
		if c.openClash {
			tagged++
		}
	}
	start := time.Now()
	st, err := occupied(ds, start.Unix())
	if err != nil {
		t.Fatal(err)
	}
	busy := 0
	for _, m := range st {
		busy += len(m.busy)
	}
	t.Log("targets", len(ds), "tagged", tagged, "mapped", busy, "scan", time.Since(start))
	if len(ds) != len(st) {
		t.Fatal("target count mismatch")
	}
}

func TestLocalCounters(t *testing.T) {
	var text string
	for i, k := range []string{"cursor", "attempt", "retry", "empty", "inactive", "probe", "non_initial"} {
		text += fmt.Sprintf("counter packets %d bytes 200 jump something comment \"target:%s\"\n", i+1, k)
	}
	c, err := parseCounters(text)
	if err != nil || c["target"] != (counters{1, 2, 3, 4, 5, 6, 7, 0}) {
		t.Fatal(c, err)
	}
	for _, bad := range []string{text + text, strings.Replace(text, "target:probe", "wrong:probe", 1)} {
		if _, err := parseCounters(bad); err == nil {
			t.Fatal("invalid counters")
		}
	}
	if os.Getenv("CHECK_WAN") == "1" {
		got, err := readCounters()
		if err != nil || len(got) == 0 {
			t.Fatal("live counters", len(got), err)
		}
	}
}
