package main

import (
	"strings"
	"testing"
	"time"
)

func TestRunHostIsTakenFromTheLastJSONObject(t *testing.T) {
	// meda prints pretty JSON from inner steps before the run summary.
	out := `{
  "step": "netns",
  "host": "10.99.0.1"
}
{"vm": "packer-win-1", "host": "10.201.3.2", "image": "w:1"}
`
	host, err := runHost(out)
	if err != nil || host != "10.201.3.2" {
		t.Fatalf("got %q, %v", host, err)
	}
	if _, err := runHost("no json here"); err == nil {
		t.Fatal("want an error without JSON")
	}
	if _, err := runHost(`{"vm": "x"}`); err == nil {
		t.Fatal("want an error without a host")
	}
}

func TestBootWatchReadyAfterGuestSaysSo(t *testing.T) {
	w := newBootWatch(t0, bootLimits{FirstOutput: 2 * time.Minute, Stall: 2 * time.Minute, Budget: 20 * time.Minute})
	ready, err := w.Observe(at(30), "meda-boot: start\n")
	if ready || err != nil {
		t.Fatalf("not ready yet: %v %v", ready, err)
	}
	ready, err = w.Observe(at(90), "meda-boot: start\nmeda-boot: ready\n")
	if !ready || err != nil {
		t.Fatalf("want ready: %v %v", ready, err)
	}
}

func TestBootWatchFailures(t *testing.T) {
	limits := bootLimits{FirstOutput: 2 * time.Minute, Stall: 2 * time.Minute, Budget: 20 * time.Minute}
	cases := []struct {
		name   string
		steps  []string // serial at 0s, 100s, 200s, ...
		reason string
	}{
		{"silent", []string{"", "", ""}, "no serial output within 2m0s"},
		{"stuck", []string{"x", "x", "x"}, "serial quiet for 2m0s"},
		{"guest failure", []string{"meda-boot: FAILED: sshd did not start\n"}, "guest reported FAILED: sshd did not start"},
	}
	for _, c := range cases {
		w := newBootWatch(t0, limits)
		var err error
		for i, s := range c.steps {
			if _, err = w.Observe(at(100*i), s); err != nil {
				break
			}
		}
		if err == nil || !strings.Contains(err.Error(), c.reason) {
			t.Errorf("%s: want %q, got %v", c.name, c.reason, err)
		}
	}
}

func TestBootWatchBudget(t *testing.T) {
	w := newBootWatch(t0, bootLimits{FirstOutput: time.Hour, Stall: time.Hour, Budget: 100 * time.Second})
	serial := ""
	var err error
	for s := 0; s <= 110 && err == nil; s += 10 {
		serial += "."
		_, err = w.Observe(at(s), serial)
	}
	if err == nil || !strings.Contains(err.Error(), "not ready within 1m40s") {
		t.Fatalf("got %v", err)
	}
}

func TestSmokeRunAsksForAutologonOnlyWhenSet(t *testing.T) {
	c := &ISOConfig{Config: Config{Memory: "8G", CPUs: 4}}
	plain := strings.Join(smokeRunArgs(c, "w:1", "vm1"), " ")
	if plain != "--json run w:1 --name vm1 --memory 8G --cpus 4" {
		t.Fatalf("got %q", plain)
	}
	c.WindowsAutologon = true
	if got := strings.Join(smokeRunArgs(c, "w:1", "vm1"), " "); !strings.HasSuffix(got, " --windows-autologon") {
		t.Fatalf("got %q", got)
	}
}

func TestMemoryMB(t *testing.T) {
	for in, want := range map[string]int{"8G": 8192, "4096M": 4096, "2g": 2048} {
		if got, err := memoryMB(in); err != nil || got != want {
			t.Errorf("%s: got %d, %v", in, got, err)
		}
	}
	for _, bad := range []string{"8", "G", "-1G", "8T"} {
		if _, err := memoryMB(bad); err == nil {
			t.Errorf("%s: want an error", bad)
		}
	}
}
