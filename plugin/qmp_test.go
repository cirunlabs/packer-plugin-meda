package main

import (
	"bufio"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeQMP serves one QMP connection the way QEMU does: a greeting, then a
// reply per command. It records the commands it got.
func fakeQMP(t *testing.T, reply func(cmd map[string]any) string) (string, <-chan map[string]any) {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "qmp.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	got := make(chan map[string]any, 16)
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		defer func() { _ = c.Close() }()
		_, _ = c.Write([]byte(`{"QMP": {"version": {}, "capabilities": []}}` + "\n"))
		r := bufio.NewReader(c)
		for {
			line, err := r.ReadBytes('\n')
			if err != nil {
				close(got)
				return
			}
			var cmd map[string]any
			_ = json.Unmarshal(line, &cmd)
			got <- cmd
			// An unrelated event first, as QEMU may send one at any time.
			_, _ = c.Write([]byte(`{"event": "RTC_CHANGE", "data": {}}` + "\n"))
			_, _ = c.Write([]byte(reply(cmd) + "\n"))
		}
	}()
	return sock, got
}

func TestQMPScreendumpWritesPNG(t *testing.T) {
	dir := t.TempDir()
	sock, got := fakeQMP(t, func(cmd map[string]any) string {
		if cmd["execute"] == "screendump" {
			args := cmd["arguments"].(map[string]any)
			// 2x1 binary PPM: one red, one blue pixel.
			_ = os.WriteFile(args["filename"].(string), append([]byte("P6\n2 1\n255\n"), 255, 0, 0, 0, 0, 255), 0o600)
		}
		return `{"return": {}}`
	})
	png := filepath.Join(dir, "screen.png")
	if err := qmpScreenshot(sock, png); err != nil {
		t.Fatal(err)
	}
	if c := <-got; c["execute"] != "qmp_capabilities" {
		t.Fatalf("first command must negotiate capabilities, got %v", c)
	}
	data, err := os.ReadFile(png)
	if err != nil {
		t.Fatal(err)
	}
	if string(data[1:4]) != "PNG" {
		t.Fatalf("not a PNG: %q", data[:8])
	}
}

func TestQMPErrorIsReported(t *testing.T) {
	sock, _ := fakeQMP(t, func(cmd map[string]any) string {
		if cmd["execute"] == "send-key" {
			return `{"error": {"class": "GenericError", "desc": "no keyboard"}}`
		}
		return `{"return": {}}`
	})
	err := qmpPressEnter(sock)
	if err == nil || err.Error() != "qmp send-key: no keyboard" {
		t.Fatalf("want the QMP error, got %v", err)
	}
}

func TestQMPDiskOpsSumsEveryDrive(t *testing.T) {
	sock, _ := fakeQMP(t, func(cmd map[string]any) string {
		if cmd["execute"] == "query-blockstats" {
			// One line, as QEMU sends every reply.
			return `{"return": [` +
				`{"device": "root", "stats": {"rd_operations": 10, "wr_operations": 200, "flush_operations": 3, "rd_bytes": 4096}},` +
				`{"device": "cd0", "stats": {"rd_operations": 4000, "wr_operations": 0, "flush_operations": 0}},` +
				`{"node-name": "nameless", "stats": {"rd_operations": 1, "wr_operations": 1, "flush_operations": 1}}]}`
		}
		return `{"return": {}}`
	})
	got, err := qmpDiskOps(sock)
	if err != nil {
		t.Fatal(err)
	}
	if want := int64(10 + 200 + 3 + 4000 + 1 + 1 + 1); got != want {
		t.Fatalf("disk operations = %d, want %d", got, want)
	}
}

func TestQMPDiskOpsReportsAQEMUError(t *testing.T) {
	sock, _ := fakeQMP(t, func(cmd map[string]any) string {
		if cmd["execute"] == "query-blockstats" {
			return `{"error": {"class": "GenericError", "desc": "no block devices"}}`
		}
		return `{"return": {}}`
	})
	if _, err := qmpDiskOps(sock); err == nil || !strings.Contains(err.Error(), "no block devices") {
		t.Fatalf("want QEMU's error, got %v", err)
	}
}
