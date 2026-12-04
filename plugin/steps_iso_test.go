package main

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strings"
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

// A unix socket path is limited to about 100 bytes by the kernel. A CI
// workspace plus output_directory is easily longer, and so can be the temp
// dir. QEMU must still be able to open its QMP socket.
func TestQMPSocketCanBeOpenedWhateverThePathLengths(t *testing.T) {
	long := filepath.Join(t.TempDir(), strings.Repeat("deep-workspace-directory/", 6))
	if err := os.MkdirAll(long, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", long)
	sock, remove, err := qmpSocket()
	if err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatalf("the QMP socket cannot be opened at %q (%d bytes): %v", sock, len(sock), err)
	}
	_ = l.Close()
	if fi, err := os.Stat(filepath.Dir(sock)); err != nil || fi.Mode().Perm()&0o077 != 0 {
		t.Fatalf("the socket's directory must be private to the build user: %v %v", fi, err)
	}
	remove()
	if _, err := os.Stat(filepath.Dir(sock)); !os.IsNotExist(err) {
		t.Fatalf("socket directory still there after cleanup: %v", err)
	}
}
