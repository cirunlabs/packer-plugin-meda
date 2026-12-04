package main

import (
	"fmt"
	"strings"
	"time"
)

// Serial lines the guest build script (meda-setup.ps1) writes to COM1.
const (
	setupStartLine  = "meda-setup: start"
	setupFailedLine = "meda-setup: FAILED"
	setupLinePrefix = "meda-setup: "
)

// firmwareBootLine is what OVMF prints each time it starts a boot entry.
const firmwareBootLine = "BdsDxe: starting Boot"

// maxFirmwareBoots is the most boot entry starts a stage may see: an
// install boots the DVD once and the disk two or three times, every other
// stage boots once. More than this is a VM restarting in a loop, whose
// growing serial log must not pass for progress.
const maxFirmwareBoots = 6

type watchLimits struct {
	// Marker is the serial line suffix ("meda-setup: <Marker>") the guest
	// prints right before it powers off at the end of a good stage.
	Marker string
	// StartBudget: time from boot until the guest script starts.
	StartBudget time.Duration
	// StageBudget: time from the script's start until power-off.
	StageBudget time.Duration
	// Stall: longest time without progress. Before the script starts, a
	// screen change or disk activity counts as progress (Windows Setup
	// draws but prints nothing, and on a slow host it can show an
	// unchanging screen while it still reads and writes the disk); after
	// it starts only new serial output does.
	Stall time.Duration
}

// stageWatch decides from the build VM's serial log, screen and disk
// activity whether a stage is still making progress.
type stageWatch struct {
	limits      watchLimits
	start       time.Time
	lastChange  time.Time
	scriptStart time.Time
	serialLen   int
	screen      string
	diskOps     int64
}

func newStageWatch(start time.Time, limits watchLimits) *stageWatch {
	return &stageWatch{limits: limits, start: start, lastChange: start}
}

// Observe records the serial log, screen hash and count of disk
// operations seen at now. It returns an error as soon as the stage failed
// or stopped making progress.
func (w *stageWatch) Observe(now time.Time, serial, screenHash string, diskOps int64) error {
	if line := failureLine(serial); line != "" {
		return fmt.Errorf("guest reported %s", line)
	}
	if n := strings.Count(serial, firmwareBootLine); n > maxFirmwareBoots {
		return fmt.Errorf("boot loop: the build VM restarted %d times in this stage", n)
	}
	if len(serial) != w.serialLen {
		w.serialLen = len(serial)
		w.lastChange = now
	}
	if w.scriptStart.IsZero() && strings.Contains(serial, setupStartLine) {
		w.scriptStart = now
	}
	if w.scriptStart.IsZero() {
		if screenHash != "" && screenHash != w.screen {
			w.screen = screenHash
			w.lastChange = now
		}
		if diskOps != w.diskOps {
			w.diskOps = diskOps
			w.lastChange = now
		}
		if now.Sub(w.start) > w.limits.StartBudget {
			return fmt.Errorf("guest script did not start within %s", w.limits.StartBudget)
		}
		if now.Sub(w.lastChange) > w.limits.Stall {
			return fmt.Errorf("no serial output, no screen change and no disk activity for %s (a dialog waiting for input?)", w.limits.Stall)
		}
		return nil
	}
	if now.Sub(w.scriptStart) > w.limits.StageBudget {
		return fmt.Errorf("guest script not finished within %s", w.limits.StageBudget)
	}
	if now.Sub(w.lastChange) > w.limits.Stall {
		return fmt.Errorf("guest script went quiet for %s (it logs at least every 10 s)", w.limits.Stall)
	}
	return nil
}

// Exited checks the serial log once the VM has powered off.
func (w *stageWatch) Exited(serial string) error {
	if line := failureLine(serial); line != "" {
		return fmt.Errorf("guest reported %s", line)
	}
	if !strings.Contains(serial, setupLinePrefix+w.limits.Marker) {
		return fmt.Errorf("build VM exited without the '%s' marker", w.limits.Marker)
	}
	return nil
}

// failureLine returns the last failure line of the guest script, without
// its prefix, or "".
func failureLine(serial string) string {
	i := strings.LastIndex(serial, setupFailedLine)
	if i < 0 {
		return ""
	}
	line := serial[i+len(setupLinePrefix):]
	if j := strings.IndexAny(line, "\r\n"); j >= 0 {
		line = line[:j]
	}
	return line
}
