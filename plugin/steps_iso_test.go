package main

import (
	"context"
	"reflect"
	"testing"
	"time"
)

func TestNewLinesStreamsOnlyCompleteLinesOnce(t *testing.T) {
	seen := 0
	if got := newLines([]byte("a\r\nb"), &seen); !reflect.DeepEqual(got, []string{"a"}) {
		t.Fatalf("got %q", got)
	}
	if got := newLines([]byte("a\r\nb"), &seen); got != nil {
		t.Fatalf("nothing new: got %q", got)
	}
	if got := newLines([]byte("a\r\nbc\n\nd\n"), &seen); !reflect.DeepEqual(got, []string{"bc", "d"}) {
		t.Fatalf("got %q", got)
	}
}

func TestCaptureReturnsWhenAChildKeepsStdoutOpen(t *testing.T) {
	// meda exits while a process it started still holds its stdout.
	start := time.Now()
	out, err := captureStdout(context.Background(), time.Second, "sh", "-c", `sleep 30 2>/dev/null & echo '{"host": "10.0.0.2"}'`)
	if err != nil || out != "{\"host\": \"10.0.0.2\"}\n" {
		t.Fatalf("got %q, %v", out, err)
	}
	if time.Since(start) > 10*time.Second {
		t.Fatal("waited for the child")
	}
	if _, err := captureStdout(context.Background(), time.Second, "sh", "-c", "echo oops; exit 3"); err == nil {
		t.Fatal("a failing command must fail")
	}
}

func TestDownloadURLKeepsArchivesWhole(t *testing.T) {
	cases := map[string]string{
		"https://example.com/go.zip":               "https://example.com/go.zip?archive=false",
		"file:///dl/PowerShell-win-x64.zip":        "file:///dl/PowerShell-win-x64.zip?archive=false",
		"https://example.com/fwlink/?linkid=2&x=y": "https://example.com/fwlink/?archive=false&linkid=2&x=y",
		"/dl/zstd-win64.zip":                       "/dl/zstd-win64.zip?archive=false",
	}
	for in, want := range cases {
		if got := downloadURL(in); got != want {
			t.Errorf("%s: got %s, want %s", in, got, want)
		}
	}
}
