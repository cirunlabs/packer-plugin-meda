package main

import "fmt"

// qemuVM is one boot of the build VM.
type qemuVM struct {
	CPUs     int
	MemoryMB int
	Code     string // OVMF code (read-only)
	Vars     string // this build's copy of the OVMF variables
	Disk     string
	Format   string // raw or qcow2
	CDROMs   []string
	Serial   string
	QMP      string
	// Blank is a file of handoverSize zero bytes (see handoverAddr).
	Blank string
}

// OVMF built from edk2-stable202511 takes whatever is in RAM in these two
// pages for a memory map and settings handed over by whoever created the
// VM. Nothing is handed over here, but QEMU keeps RAM across a guest
// reboot, and the firmware does not keep these pages for itself. What the
// Windows installer left there made the firmware report memory that does
// not exist, and the install looped in the boot manager, about once in 90
// installs. Fixed in edk2-stable202602 (commit e4f99a8554). QEMU writes a
// loader blob into RAM at every reset, before the firmware runs, so the
// pages are as empty as on a cold start.
const (
	handoverAddr = 0x812000
	handoverSize = 0x2000
)

// qemuArgs builds the QEMU command line, as test-on-kvm-host.sh in meda
// runs it. The devices match cloud-hypervisor's (modern-only virtio-blk
// and virtio-net), so the drivers Windows binds here are the ones it needs
// under meda. Nothing listens on the network: user networking is
// restricted, QMP is a unix socket and there is no display.
func qemuArgs(vm qemuVM) []string {
	args := []string{
		"-machine", "q35,accel=kvm", "-cpu", "host",
		"-smp", fmt.Sprint(vm.CPUs), "-m", fmt.Sprint(vm.MemoryMB), "-nodefaults",
		"-drive", "if=pflash,format=raw,readonly=on,file=" + vm.Code,
		"-drive", "if=pflash,format=raw,file=" + vm.Vars,
		"-drive", fmt.Sprintf("file=%s,if=none,id=root,format=%s,cache=unsafe", vm.Disk, vm.Format),
		"-device", "virtio-blk-pci,drive=root,disable-legacy=on",
	}
	for _, cd := range vm.CDROMs {
		args = append(args, "-drive", "file="+cd+",media=cdrom,readonly=on")
	}
	return append(args,
		"-netdev", "user,id=n0,restrict=on",
		"-device", "virtio-net-pci,netdev=n0,disable-legacy=on",
		"-device", fmt.Sprintf("loader,addr=0x%x,file=%s,force-raw=on", handoverAddr, vm.Blank),
		"-vga", "std", "-serial", "file:"+vm.Serial, "-display", "none",
		"-qmp", "unix:"+vm.QMP+",server=on,wait=off",
	)
}
