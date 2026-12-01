package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// runHost returns the "host" field of the last JSON object in the output
// of `meda --json run`; meda prints pretty JSON from inner steps first.
func runHost(out string) (string, error) {
	dec := map[string]any(nil)
	for i := 0; ; {
		j := strings.IndexByte(out[i:], '{')
		if j < 0 {
			break
		}
		d := json.NewDecoder(strings.NewReader(out[i+j:]))
		var obj map[string]any
		if err := d.Decode(&obj); err != nil {
			i += j + 1
			continue
		}
		dec = obj
		i += j + int(d.InputOffset())
	}
	if dec == nil {
		return "", fmt.Errorf("no JSON object in meda run output")
	}
	host, _ := dec["host"].(string)
	if host == "" {
		return "", fmt.Errorf("meda run output has no host: %v", dec)
	}
	return host, nil
}

// Serial lines meda's Windows image prints at every boot.
const (
	bootReadyLine  = "meda-boot: ready"
	bootFailedLine = "meda-boot: FAILED"
)

type bootLimits struct {
	FirstOutput time.Duration // until the first serial byte
	Stall       time.Duration // longest serial silence
	Budget      time.Duration // until the guest reports ready
}

// bootWatch follows a meda VM's serial console until the guest reports
// it is ready for SSH, failing fast when it is silent or stuck.
type bootWatch struct {
	limits     bootLimits
	start      time.Time
	lastChange time.Time
	size       int
}

func newBootWatch(start time.Time, limits bootLimits) *bootWatch {
	return &bootWatch{limits: limits, start: start, lastChange: start}
}

func (w *bootWatch) Observe(now time.Time, serial string) (bool, error) {
	if i := strings.LastIndex(serial, bootFailedLine); i >= 0 {
		line := serial[i+len("meda-boot: "):]
		if j := strings.IndexAny(line, "\r\n"); j >= 0 {
			line = line[:j]
		}
		return false, fmt.Errorf("guest reported %s", line)
	}
	if strings.Contains(serial, bootReadyLine) {
		return true, nil
	}
	if len(serial) != w.size {
		w.size = len(serial)
		w.lastChange = now
	}
	switch {
	case now.Sub(w.start) > w.limits.Budget:
		return false, fmt.Errorf("guest not ready within %s", w.limits.Budget)
	case w.size == 0 && now.Sub(w.start) > w.limits.FirstOutput:
		return false, fmt.Errorf("no serial output within %s", w.limits.FirstOutput)
	case w.size > 0 && now.Sub(w.lastChange) > w.limits.Stall:
		return false, fmt.Errorf("serial quiet for %s", w.limits.Stall)
	}
	return false, nil
}
