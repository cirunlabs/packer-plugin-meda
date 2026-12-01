package main

import (
	"strings"
	"testing"
)

func testQemuArgs() []string {
	return qemuArgs(qemuVM{
		CPUs:     4,
		MemoryMB: 8192,
		Code:     "/ovmf/code.fd",
		Vars:     "/b/vars.fd",
		Disk:     "/b/stage-configure.qcow2",
		Format:   "qcow2",
		CDROMs:   []string{"/dl/win.iso", "/dl/virtio.iso", "/b/config-configure.iso"},
		Serial:   "/b/serial-configure.log",
		QMP:      "/b/qmp.sock",
	})
}

func TestQemuArgsOpenNoNetworkPortOrDisplay(t *testing.T) {
	cmd := strings.Join(testQemuArgs(), " ")
	for _, banned := range []string{"-vnc", "-spice", "hostfwd", "tcp:", "telnet"} {
		if strings.Contains(cmd, banned) {
			t.Errorf("command line opens a port (%s): %s", banned, cmd)
		}
	}
	for _, want := range []string{"-display none", "restrict=on", "-qmp unix:/b/qmp.sock,server=on,wait=off", "-serial file:/b/serial-configure.log"} {
		if !strings.Contains(cmd, want) {
			t.Errorf("missing %q in %s", want, cmd)
		}
	}
}

func TestQemuArgsUseCloudHypervisorDeviceModels(t *testing.T) {
	// Windows binds the drivers for the devices it sees while it is built;
	// cloud-hypervisor exposes modern-only virtio, so the build must too.
	cmd := strings.Join(testQemuArgs(), " ")
	for _, want := range []string{
		"-device virtio-blk-pci,drive=root,disable-legacy=on",
		"virtio-net-pci,netdev=n0,disable-legacy=on",
		"file=/b/stage-configure.qcow2,if=none,id=root,format=qcow2",
		"-smp 4", "-m 8192",
	} {
		if !strings.Contains(cmd, want) {
			t.Errorf("missing %q in %s", want, cmd)
		}
	}
}

func TestQemuArgsAttachCDROMsInOrder(t *testing.T) {
	cmd := strings.Join(testQemuArgs(), " ")
	a := strings.Index(cmd, "file=/dl/win.iso,media=cdrom,readonly=on")
	b := strings.Index(cmd, "file=/dl/virtio.iso,media=cdrom,readonly=on")
	c := strings.Index(cmd, "file=/b/config-configure.iso,media=cdrom,readonly=on")
	if a < 0 || b < 0 || c < 0 || !(a < b && b < c) {
		t.Fatalf("CD-ROMs missing or out of order: %s", cmd)
	}
}
