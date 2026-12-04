package main

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

// A minimal QMP client. QEMU's QMP socket is a unix socket in a private
// temp directory (see qmpSocket), so nothing listens on the network.
type qmpConn struct {
	c net.Conn
	r *bufio.Reader
}

func qmpDial(sock string) (*qmpConn, error) {
	c, err := net.DialTimeout("unix", sock, 5*time.Second)
	if err != nil {
		return nil, err
	}
	_ = c.SetDeadline(time.Now().Add(30 * time.Second))
	q := &qmpConn{c: c, r: bufio.NewReader(c)}
	if _, err := q.r.ReadBytes('\n'); err != nil { // greeting
		_ = c.Close()
		return nil, err
	}
	if err := q.run("qmp_capabilities", nil); err != nil {
		_ = c.Close()
		return nil, err
	}
	return q, nil
}

func (q *qmpConn) run(name string, args any) error {
	_, err := q.query(name, args)
	return err
}

// query sends one command and returns the body of its reply.
func (q *qmpConn) query(name string, args any) (json.RawMessage, error) {
	msg := map[string]any{"execute": name}
	if args != nil {
		msg["arguments"] = args
	}
	b, _ := json.Marshal(msg)
	if _, err := q.c.Write(append(b, '\n')); err != nil {
		return nil, err
	}
	for {
		line, err := q.r.ReadBytes('\n')
		if err != nil {
			return nil, fmt.Errorf("qmp %s: %w", name, err)
		}
		var reply struct {
			Return json.RawMessage `json:"return"`
			Error  *struct {
				Desc string `json:"desc"`
			} `json:"error"`
		}
		if err := json.Unmarshal(line, &reply); err != nil {
			return nil, fmt.Errorf("qmp %s: %w", name, err)
		}
		if reply.Error != nil {
			return nil, fmt.Errorf("qmp %s: %s", name, reply.Error.Desc)
		}
		if reply.Return != nil {
			return reply.Return, nil
		}
		// An asynchronous event; keep reading.
	}
}

// qmpPressEnter sends one Enter key press (to get past OVMF's "Press any
// key to boot from CD or DVD").
func qmpPressEnter(sock string) error {
	q, err := qmpDial(sock)
	if err != nil {
		return err
	}
	defer func() { _ = q.c.Close() }()
	return q.run("send-key", map[string]any{"keys": []map[string]string{{"type": "qcode", "data": "ret"}}})
}

// qmpScreenHash returns a hash of the current screen, to tell whether
// anything changed.
func qmpScreenHash(sock, scratch string) (string, error) {
	ppm := scratch + ".ppm"
	defer func() { _ = os.Remove(ppm) }()
	if err := qmpScreendump(sock, ppm); err != nil {
		return "", err
	}
	data, err := os.ReadFile(ppm)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

// qmpScreenshot saves the current screen as a PNG.
func qmpScreenshot(sock, pngPath string) error {
	ppm := pngPath + ".ppm"
	defer func() { _ = os.Remove(ppm) }()
	if err := qmpScreendump(sock, ppm); err != nil {
		return err
	}
	return ppmToPNG(ppm, pngPath)
}

func qmpScreendump(sock, path string) error {
	q, err := qmpDial(sock)
	if err != nil {
		return err
	}
	defer func() { _ = q.c.Close() }()
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	return q.run("screendump", map[string]string{"filename": abs})
}

// ppmToPNG converts the binary 8-bit PPM (P6) QEMU's screendump writes.
func ppmToPNG(src, dst string) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	var fields []string
	pos := 0
	for len(fields) < 4 {
		for pos < len(data) && isSpace(data[pos]) {
			pos++
		}
		if pos < len(data) && data[pos] == '#' {
			i := bytes.IndexByte(data[pos:], '\n')
			if i < 0 {
				return fmt.Errorf("%s: truncated PPM header", src)
			}
			pos += i + 1
			continue
		}
		end := pos
		for end < len(data) && !isSpace(data[end]) {
			end++
		}
		if end == pos {
			return fmt.Errorf("%s: truncated PPM header", src)
		}
		fields = append(fields, string(data[pos:end]))
		pos = end
	}
	w, err1 := strconv.Atoi(fields[1])
	h, err2 := strconv.Atoi(fields[2])
	if fields[0] != "P6" || fields[3] != "255" || err1 != nil || err2 != nil {
		return fmt.Errorf("%s: not an 8-bit P6 PPM", src)
	}
	pix := data[pos+1:]
	if len(pix) < w*h*3 {
		return fmt.Errorf("%s: short PPM pixel data", src)
	}
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := 0; i < w*h; i++ {
		img.Set(i%w, i/w, color.RGBA{pix[3*i], pix[3*i+1], pix[3*i+2], 255})
	}
	f, err := os.Create(dst)
	if err != nil {
		return err
	}
	if err := png.Encode(f, img); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

func isSpace(b byte) bool { return b == ' ' || b == '\n' || b == '\r' || b == '\t' }

// qmpDiskOps returns how many read, write and flush operations the guest
// has done on all its drives so far: a number that keeps growing while
// the guest does any disk work, whatever is on its screen.
func qmpDiskOps(sock string) (int64, error) {
	q, err := qmpDial(sock)
	if err != nil {
		return 0, err
	}
	defer func() { _ = q.c.Close() }()
	raw, err := q.query("query-blockstats", nil)
	if err != nil {
		return 0, err
	}
	var drives []struct {
		Stats struct {
			Read  int64 `json:"rd_operations"`
			Write int64 `json:"wr_operations"`
			Flush int64 `json:"flush_operations"`
		} `json:"stats"`
	}
	if err := json.Unmarshal(raw, &drives); err != nil {
		return 0, fmt.Errorf("qmp query-blockstats: %w", err)
	}
	var ops int64
	for _, d := range drives {
		ops += d.Stats.Read + d.Stats.Write + d.Stats.Flush
	}
	return ops, nil
}
