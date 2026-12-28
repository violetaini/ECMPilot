// SPDX-License-Identifier: GPL-3.0-only
package main

import (
	"fmt"
	"strings"
	"testing"
)

func TestHealthBypass(t *testing.T) {
	d := newDaemon(config{name: "demo", mode: "live"}, link{ip: "192.0.2.9", index: 2}, 0)
	rules := d.install()
	i := strings.Index(rules, "demo:health")
	if i < 0 || i >= strings.Index(rules, "jump select_demo") || !strings.Contains(rules, fmt.Sprintf("meta iif 0 meta mark %d meta l4proto tcp counter masquerade to :1024-60999", healthMark)) {
		t.Fatal(rules)
	}
	state := map[*daemon]mapping{d: {busy: map[int]bool{}, closing: map[int]bool{}}}
	groups := map[int]map[reply]*daemon{567: {{"192.0.2.1", "192.0.2.9"}: d}}
	line := func(mark, p int) string {
		return fmt.Sprintf("tcp 6 60 ESTABLISHED src=192.0.2.9 dst=192.0.2.1 sport=40000 dport=567 src=192.0.2.1 dst=192.0.2.9 sport=567 dport=%d mark=%d id=123\n", p, mark)
	}
	_, err := scanMappings(strings.NewReader(line(healthMark, 40001)+line(0, 61001)), false, groups, state, 10)
	if err != nil || state[d].active != 1 || len(state[d].busy) != 2 || state[d].connections[0].Port != 61001 {
		t.Fatal(err, state[d])
	}
	var dump string
	for _, k := range []string{"cursor", "attempt", "retry", "empty", "inactive", "probe", "non_initial", "health"} {
		dump += "counter packets 7 bytes 420 comment " + fmt.Sprintf("%q", "demo:"+k) + "\n"
	}
	counters, err := parseCounters(dump)
	if err != nil || counters["demo"].Health != 7 {
		t.Fatal(err, counters)
	}
}
