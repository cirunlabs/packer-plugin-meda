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

type bootLimits struct {
	FirstOutput time.Duration // until the first serial byte
	Stall       time.Duration // longest serial silence
	Budget      time.Duration // until the guest reports ready
}

// bootWatch follows a booting meda VM until its sshd answers, failing
// fast when the VM shows no progress.
type bootWatch struct {
	limits     bootLimits
	start      time.Time
	lastChange time.Time
	size       int
	disk       int64
}

func newBootWatch(start time.Time, limits bootLimits) *bootWatch {
	return &bootWatch{limits: limits, start: start, lastChange: start}
}

// bootSample is what the host can see of a booting VM.
type bootSample struct {
	Serial      string // the VM's serial log so far
	DiskBytes   int64  // bytes the VM's root disk holds
	SSHPortOpen bool   // the guest's sshd accepts TCP connections
}

// Observe records a sample. The guest is ready once sshd answers (the
// login step that follows proves user and key). New serial output or
// root-disk writes count as progress: Windows sets up devices and runs
// specialize after sysprep for minutes without a serial line.
func (w *bootWatch) Observe(now time.Time, s bootSample) (bool, error) {
	if s.SSHPortOpen {
		return true, nil
	}
	if len(s.Serial) != w.size || s.DiskBytes != w.disk {
		w.size = len(s.Serial)
		w.disk = s.DiskBytes
		w.lastChange = now
	}
	switch {
	case now.Sub(w.start) > w.limits.Budget:
		return false, fmt.Errorf("guest not ready within %s", w.limits.Budget)
	case w.size == 0 && now.Sub(w.start) > w.limits.FirstOutput:
		return false, fmt.Errorf("no serial output within %s", w.limits.FirstOutput)
	case w.size > 0 && now.Sub(w.lastChange) > w.limits.Stall:
		return false, fmt.Errorf("no serial output and no disk writes for %s", w.limits.Stall)
	}
	return false, nil
}
