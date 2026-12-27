// SPDX-License-Identifier: GPL-3.0-only
package main

import (
	"encoding/json"
	"os"
	"runtime"
	"testing"
	"time"
)

func TestReadCost(t *testing.T) {
	if os.Getenv("COST") != "1" {
		t.Skip()
	}
	cfg, err := loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	e := engine{}
	w, err := currentLink(cfg.targets[0].device)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cfg.targets {
		d := newDaemon(c, w, 0)
		d.freshBuffer = e.freshScratch[:0]
		e.targets = append(e.targets, d)
	}
	runtime.GC()
	var a, b runtime.MemStats
	runtime.ReadMemStats(&a)
	start := time.Now()
	for i := 0; i < 6; i++ {
		now := time.Now().Unix()
		ct, err := occupied(e.targets, now)
		if err != nil {
			t.Fatal(err)
		}
		_, err = readCounters()
		if err != nil {
			t.Fatal(err)
		}
		data := map[string]any{}
		for _, d := range e.targets {
			d.busy = ct[d].busy
			d.candidates(now)
			data[d.id] = d.status(now)
		}
		if _, err = json.Marshal(data); err != nil {
			t.Fatal(err)
		}
	}
	runtime.ReadMemStats(&b)
	t.Log(len(e.targets), "round", time.Since(start)/6, "collections", b.NumGC-a.NumGC, "MiB", float64(b.Sys-b.HeapReleased)/1048576)
}
