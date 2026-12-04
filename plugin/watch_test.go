package main

import (
	"strings"
	"testing"
	"time"
)

var t0 = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

func newTestWatch() *stageWatch {
	return newStageWatch(t0, watchLimits{
		Marker:      "checkpoint: installed",
		StartBudget: 60 * time.Minute,
		StageBudget: 5 * time.Minute,
		Stall:       90 * time.Second,
	})
}

func at(s int) time.Time { return t0.Add(time.Duration(s) * time.Second) }

func TestStageWatchScreenChangesKeepInstallAlive(t *testing.T) {
	w := newTestWatch()
	// No serial output yet: Windows Setup only draws on the screen.
	for s, hash := range []string{"a", "b", "c", "d"} {
		if err := w.Observe(at(80*(s+1)), "", hash, 0); err != nil {
			t.Fatalf("screen changing every 80s must not fail: %v", err)
		}
	}
}

func TestStageWatchFailsWhenNeitherScreenNorSerialChanges(t *testing.T) {
	w := newTestWatch()
	if err := w.Observe(at(10), "", "a", 0); err != nil {
		t.Fatal(err)
	}
	err := w.Observe(at(101), "", "a", 0)
	if err == nil || !strings.Contains(err.Error(), "no serial output, no screen change and no disk activity for 1m30s") {
		t.Fatalf("want a stall error, got %v", err)
	}
}

func TestStageWatchOnlySerialCountsOnceTheScriptRuns(t *testing.T) {
	w := newTestWatch()
	serial := "meda-setup: start stage prepare\n"
	if err := w.Observe(at(10), serial, "a", 0); err != nil {
		t.Fatal(err)
	}
	// The screen keeps changing (a clock, a spinner) but the script is silent.
	err := w.Observe(at(50), serial, "b", 0)
	if err != nil {
		t.Fatal(err)
	}
	err = w.Observe(at(101), serial, "c", 0)
	if err == nil || !strings.Contains(err.Error(), "went quiet for 1m30s") {
		t.Fatalf("want a quiet-script error, got %v", err)
	}
}

func TestStageWatchFailsOnGuestFailureMarker(t *testing.T) {
	w := newTestWatch()
	err := w.Observe(at(10), "meda-setup: start\nmeda-setup: FAILED: pnputil exited 1\n", "a", 0)
	if err == nil || !strings.Contains(err.Error(), "FAILED: pnputil exited 1") {
		t.Fatalf("want the guest's failure line, got %v", err)
	}
}

func TestStageWatchStartBudget(t *testing.T) {
	w := newStageWatch(t0, watchLimits{Marker: "m", StartBudget: 100 * time.Second, StageBudget: time.Hour, Stall: time.Hour})
	if err := w.Observe(at(99), "", "a", 0); err != nil {
		t.Fatal(err)
	}
	err := w.Observe(at(101), "", "b", 0)
	if err == nil || !strings.Contains(err.Error(), "did not start within 1m40s") {
		t.Fatalf("want start budget error, got %v", err)
	}
}

func TestStageWatchStageBudgetCountsFromScriptStart(t *testing.T) {
	w := newStageWatch(t0, watchLimits{Marker: "m", StartBudget: time.Hour, StageBudget: 100 * time.Second, Stall: time.Hour})
	serial := "meda-setup: start\n"
	if err := w.Observe(at(500), serial, "a", 0); err != nil {
		t.Fatal(err)
	}
	serial += "step\n"
	if err := w.Observe(at(599), serial, "a", 0); err != nil {
		t.Fatalf("99s after start must be fine: %v", err)
	}
	serial += "step\n"
	err := w.Observe(at(601), serial, "a", 0)
	if err == nil || !strings.Contains(err.Error(), "not finished within 1m40s") {
		t.Fatalf("want stage budget error, got %v", err)
	}
}

func TestStageWatchExitNeedsTheMarker(t *testing.T) {
	w := newTestWatch()
	if err := w.Exited("meda-setup: start\nmeda-setup: checkpoint: installed\n"); err != nil {
		t.Fatalf("marker present: %v", err)
	}
	err := w.Exited("meda-setup: start\n")
	if err == nil || !strings.Contains(err.Error(), "exited without the 'checkpoint: installed' marker") {
		t.Fatalf("want missing marker error, got %v", err)
	}
	err = w.Exited("meda-setup: checkpoint: installed\nmeda-setup: FAILED: late\n")
	if err == nil || !strings.Contains(err.Error(), "FAILED: late") {
		t.Fatalf("a failure line wins over the marker, got %v", err)
	}
}

// A VM that restarts over and over prints a new firmware line each time, so
// its serial log keeps growing; that must not pass for progress.
func TestStageWatchFailsOnBootLoop(t *testing.T) {
	w := newTestWatch()
	disk := "BdsDxe: starting Boot000B \"Windows Boot Manager\" from HD(1,GPT,0,0x800,0x82000)/\\EFI\\Microsoft\\Boot\\bootmgfw.efi\r\n"
	serial := "BdsDxe: starting Boot0002 \"UEFI QEMU DVD-ROM QM00001 \" from PciRoot(0x0)/Pci(0x1F,0x2)/Sata(0x0,0xFFFF,0x0)\r\n"
	if err := w.Observe(at(10), serial, "setup", 0); err != nil {
		t.Fatal(err)
	}
	// A normal install: Windows Setup restarts into the disk a few times.
	for i := 0; i < 3; i++ {
		serial += disk
		if err := w.Observe(at(240+40*i), serial, "setup", 0); err != nil {
			t.Fatalf("restart %d of a normal install must not fail: %v", i+1, err)
		}
	}
	// A boot loop: the firmware starts the disk again every 5 s.
	var err error
	s := 360
	for ; s < 3600 && err == nil; s += 5 {
		serial += disk
		err = w.Observe(at(s), serial, "setup", 0)
	}
	if err == nil || !strings.Contains(err.Error(), "boot loop") {
		t.Fatalf("want a boot loop error, got %v", err)
	}
	if s > 360+60 {
		t.Fatalf("boot loop reported after %ds of looping, want within a minute", s-360)
	}
}

// On a slow host Windows Setup can show a black, unchanging screen and
// print nothing for minutes while it still reads and writes the disk.
func TestStageWatchDiskActivityKeepsInstallAlive(t *testing.T) {
	w := newTestWatch()
	for i := 1; i <= 6; i++ {
		if err := w.Observe(at(60*i), "", "black", int64(1000*i)); err != nil {
			t.Fatalf("disk activity at %ds must count as progress: %v", 60*i, err)
		}
	}
	// The disk goes quiet as well: now it is a stall.
	err := w.Observe(at(360+91), "", "black", 6000)
	if err == nil || !strings.Contains(err.Error(), "no disk activity for 1m30s") {
		t.Fatalf("want a stall error naming disk activity, got %v", err)
	}
}

// Once the guest script runs it logs at least every 10 s; disk activity
// alone must not hide a script that went quiet.
func TestStageWatchDiskActivityDoesNotCountOnceTheScriptRuns(t *testing.T) {
	w := newTestWatch()
	serial := "meda-setup: start stage prepare\n"
	if err := w.Observe(at(10), serial, "a", 100); err != nil {
		t.Fatal(err)
	}
	err := w.Observe(at(101), serial, "a", 99999)
	if err == nil || !strings.Contains(err.Error(), "went quiet for 1m30s") {
		t.Fatalf("want a quiet-script error, got %v", err)
	}
}
