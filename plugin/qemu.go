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
}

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
		"-vga", "std", "-serial", "file:"+vm.Serial, "-display", "none",
		"-qmp", "unix:"+vm.QMP+",server=on,wait=off",
	)
}
