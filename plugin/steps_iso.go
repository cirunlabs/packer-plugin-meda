package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/hashicorp/packer-plugin-sdk/multistep"
	"github.com/hashicorp/packer-plugin-sdk/packer"
)

const pollInterval = 5 * time.Second

func halt(state multistep.StateBag, err error) multistep.StepAction {
	state.Put("error", err)
	state.Get("ui").(packer.Ui).Error(err.Error())
	return multistep.ActionHalt
}

// runLogged runs a command and shows its output line by line as it runs.
func runLogged(ctx context.Context, ui packer.Ui, name string, args ...string) error {
	ui.Say(fmt.Sprintf("$ %s %s", name, strings.Join(args, " ")))
	cmd := exec.CommandContext(ctx, name, args...)
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		return err
	}
	sc := bufio.NewScanner(out)
	for sc.Scan() {
		ui.Say("  " + sc.Text())
	}
	if err := cmd.Wait(); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	return nil
}

// newLines returns the complete lines of data after offset *seen and
// advances it.
func newLines(data []byte, seen *int) []string {
	if *seen > len(data) {
		*seen = 0
	}
	chunk := data[*seen:]
	end := bytes.LastIndexByte(chunk, '\n')
	if end < 0 {
		return nil
	}
	*seen += end + 1
	var lines []string
	for _, l := range strings.Split(string(chunk[:end]), "\n") {
		if l = strings.TrimRight(l, "\r"); l != "" {
			lines = append(lines, l)
		}
	}
	return lines
}

func lastLines(path string, n int) string {
	data, _ := os.ReadFile(path)
	lines := strings.Split(strings.TrimRight(string(data), "\r\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// memoryMB converts meda's memory notation (8G, 4096M) to MiB.
func memoryMB(s string) (int, error) {
	s = strings.TrimSpace(strings.ToUpper(s))
	mult := 1
	switch {
	case strings.HasSuffix(s, "G"):
		mult, s = 1024, strings.TrimSuffix(s, "G")
	case strings.HasSuffix(s, "M"):
		s = strings.TrimSuffix(s, "M")
	default:
		return 0, fmt.Errorf("memory %q: want a size like 8G or 4096M", s)
	}
	n, err := strconv.Atoi(s)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("memory %q: want a size like 8G or 4096M", s)
	}
	return n * mult, nil
}

// stepInstallStages runs every build stage under QEMU. Each stage boots
// from a copy-on-write overlay of the previous stage's disk with a fresh
// config CD, and ends when the guest prints the stage marker and powers
// off. A stage with no progress (serial, screen or disk activity) for
// stall_timeout fails at once with a screenshot and the last serial lines
// kept in output_directory.
type stepInstallStages struct {
	qemu       *exec.Cmd
	removeSock func()
}

// maxSocketPath stays below the kernel's limit for a unix socket path
// (108 bytes on Linux, 104 on macOS, including the terminator).
const maxSocketPath = 100

// qmpSocket returns a path for QEMU's QMP socket inside a new directory
// only the build user can enter, and a function that removes both. The
// directory is under the system temp dir, not output_directory: a CI
// workspace plus output_directory is easily longer than a socket path
// may be. /tmp is used when the temp dir itself is too long.
func qmpSocket() (string, func(), error) {
	var lastErr error
	for _, base := range []string{os.TempDir(), "/tmp"} {
		dir, err := os.MkdirTemp(base, "meda-qmp-")
		if err != nil {
			lastErr = err
			continue
		}
		sock := filepath.Join(dir, "qmp.sock")
		if len(sock) <= maxSocketPath {
			return sock, func() { _ = os.RemoveAll(dir) }, nil
		}
		_ = os.RemoveAll(dir)
		lastErr = fmt.Errorf("%s is longer than a unix socket path may be", sock)
	}
	return "", nil, fmt.Errorf("no directory for the QMP socket: %w", lastErr)
}

func (s *stepInstallStages) Run(ctx context.Context, state multistep.StateBag) multistep.StepAction {
	c := state.Get("iso_config").(*ISOConfig)
	ui := state.Get("ui").(packer.Ui)
	out, err := filepath.Abs(c.OutputDir)
	if err != nil {
		return halt(state, err)
	}
	if _, err := os.Stat(out); err == nil {
		if !c.PackerForce {
			return halt(state, fmt.Errorf("output_directory %s exists; remove it or use -force", out))
		}
		if err := os.RemoveAll(out); err != nil {
			return halt(state, err)
		}
	}
	if err := os.MkdirAll(out, 0o700); err != nil {
		return halt(state, err)
	}
	state.Put("output_dir", out)
	mem, err := memoryMB(c.Memory)
	if err != nil {
		return halt(state, err)
	}
	vars := filepath.Join(out, "vars.fd")
	if err := copyFile(c.OVMFVars, vars); err != nil {
		return halt(state, fmt.Errorf("copy OVMF vars: %w", err))
	}
	blank := filepath.Join(out, "handover.zero")
	if err := os.WriteFile(blank, make([]byte, handoverSize), 0o600); err != nil {
		return halt(state, err)
	}

	cd := configCD{
		Files:          c.ConfigFiles,
		Downloads:      map[string]string{},
		Values:         c.ConfigValues,
		AnswerFile:     c.AnswerFile,
		AnswerFileVars: c.AnswerFileVars,
	}
	for _, d := range c.ConfigDownloads {
		cd.Downloads[d.Name] = state.Get(downloadKey(d.Name)).(string)
	}

	sock, removeSock, err := qmpSocket()
	if err != nil {
		return halt(state, err)
	}
	s.removeSock = removeSock

	prev, prevFmt := "", ""
	for i, st := range c.Stages {
		disk, format := filepath.Join(out, fmt.Sprintf("stage-%d-%s.raw", i, st.Name)), "raw"
		args := []string{"create", "-q", "-f", "raw", disk, c.DiskSize}
		if prev != "" {
			disk, format = filepath.Join(out, fmt.Sprintf("stage-%d-%s.qcow2", i, st.Name)), "qcow2"
			args = []string{"create", "-q", "-f", "qcow2", "-b", prev, "-F", prevFmt, disk}
		}
		if err := runLogged(ctx, ui, c.QemuImgBinary, args...); err != nil {
			return halt(state, err)
		}
		iso, err := s.writeConfigCD(ctx, c, cd, out, st)
		if err != nil {
			return halt(state, fmt.Errorf("stage %s: config CD: %w", st.Name, err))
		}
		var cdroms []string
		for _, m := range st.Media {
			cdroms = append(cdroms, state.Get(downloadKey(m)).(string))
		}
		vm := qemuVM{
			CPUs: c.CPUs, MemoryMB: mem, Code: c.OVMFCode, Vars: vars,
			Disk: disk, Format: format, CDROMs: append(cdroms, iso),
			Serial: filepath.Join(out, "serial-"+st.Name+".log"),
			QMP:    sock,
			Blank:  blank,
		}
		if err := s.runStage(ctx, ui, c, st, vm); err != nil {
			return halt(state, fmt.Errorf("stage %s: %w", st.Name, err))
		}
		prev, prevFmt = disk, format
	}
	state.Put("sealed_disk", prev)
	return multistep.ActionContinue
}

func (s *stepInstallStages) writeConfigCD(ctx context.Context, c *ISOConfig, cd configCD, out string, st StageConfig) (string, error) {
	dir, err := os.MkdirTemp(out, "config-")
	if err != nil {
		return "", err
	}
	// The staging dir may hold the one-time build password.
	defer func() { _ = os.RemoveAll(dir) }()
	if err := cd.stage(dir, st.Name, st.IncludeAnswerFile); err != nil {
		return "", err
	}
	iso := filepath.Join(out, "config-"+st.Name+".iso")
	cmd := exec.CommandContext(ctx, c.ISOToolBinary, "-quiet", "-output", iso, "-volid", "MEDACFG", "-joliet", "-rock", dir)
	if b, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("%s: %w: %s", c.ISOToolBinary, err, b)
	}
	return iso, nil
}

func (s *stepInstallStages) runStage(ctx context.Context, ui packer.Ui, c *ISOConfig, st StageConfig, vm qemuVM) error {
	if err := os.WriteFile(vm.Serial, nil, 0o600); err != nil {
		return err
	}
	_ = os.Remove(vm.QMP)
	ui.Say(fmt.Sprintf("Stage %s: booting the build VM (serial log %s)", st.Name, vm.Serial))
	cmd := exec.Command(c.QemuBinary, qemuArgs(vm)...)
	var qemuOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &qemuOut, &qemuOut
	if err := cmd.Start(); err != nil {
		return err
	}
	s.qemu = cmd
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()

	if st.PressEnter {
		// Get past OVMF's "Press any key to boot from CD or DVD".
		go func() {
			for i := 0; i < 30; i++ {
				time.Sleep(time.Second)
				_ = qmpPressEnter(vm.QMP)
			}
		}()
	}

	start := time.Now()
	w := newStageWatch(start, watchLimits{
		Marker: st.Marker, StartBudget: st.StartTimeout, StageBudget: st.Timeout, Stall: c.StallTimeout,
	})
	seen, lastReport := 0, start
	shotTmp := filepath.Join(filepath.Dir(vm.Serial), "screen-now")
	fail := func(err error) error {
		shot := filepath.Join(filepath.Dir(vm.Serial), "failure-"+st.Name+".png")
		if serr := qmpScreenshot(vm.QMP, shot); serr == nil {
			ui.Error("screenshot: " + shot)
		}
		s.stopQemu()
		ui.Error(fmt.Sprintf("last serial lines of %s:\n%s", vm.Serial, lastLines(vm.Serial, 30)))
		return err
	}
	tick := time.NewTicker(pollInterval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			s.stopQemu()
			return ctx.Err()
		case err := <-exited:
			s.qemu = nil
			serial, _ := os.ReadFile(vm.Serial)
			for _, l := range newLines(serial, &seen) {
				ui.Say(fmt.Sprintf("[%s serial] %s", st.Name, l))
			}
			if werr := w.Exited(string(serial)); werr != nil {
				if err != nil {
					werr = fmt.Errorf("%w (qemu: %v: %s)", werr, err, strings.TrimSpace(qemuOut.String()))
				}
				ui.Error(fmt.Sprintf("last serial lines of %s:\n%s", vm.Serial, lastLines(vm.Serial, 30)))
				return werr
			}
			ui.Say(fmt.Sprintf("Stage %s: done in %s", st.Name, time.Since(start).Round(time.Second)))
			return nil
		case now := <-tick.C:
			serial, _ := os.ReadFile(vm.Serial)
			for _, l := range newLines(serial, &seen) {
				ui.Say(fmt.Sprintf("[%s serial] %s", st.Name, l))
			}
			// Screen and disk activity only matter until the guest script
			// starts; a failed reading counts as "no change".
			hash, diskOps := "", int64(0)
			if !bytes.Contains(serial, []byte(setupStartLine)) {
				hash, _ = qmpScreenHash(vm.QMP, shotTmp)
				diskOps, _ = qmpDiskOps(vm.QMP)
			}
			if err := w.Observe(now, string(serial), hash, diskOps); err != nil {
				return fail(err)
			}
			if now.Sub(lastReport) >= 30*time.Second {
				ui.Say(fmt.Sprintf("Stage %s: %s elapsed, last progress %s ago", st.Name,
					now.Sub(start).Round(time.Second), now.Sub(w.lastChange).Round(time.Second)))
				lastReport = now
			}
		}
	}
}

func (s *stepInstallStages) stopQemu() {
	if s.qemu == nil || s.qemu.Process == nil {
		return
	}
	_ = s.qemu.Process.Signal(syscall.SIGTERM)
	done := make(chan struct{})
	go func() {
		for s.qemu.ProcessState == nil {
			if err := s.qemu.Process.Signal(syscall.Signal(0)); err != nil {
				break
			}
			time.Sleep(200 * time.Millisecond)
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		_ = s.qemu.Process.Kill()
	}
	s.qemu = nil
}

// Cleanup stops QEMU and removes the stage disks and config CDs; serial
// logs and failure screenshots stay in output_directory.
func (s *stepInstallStages) Cleanup(state multistep.StateBag) {
	s.stopQemu()
	if s.removeSock != nil {
		s.removeSock()
	}
	out, ok := state.GetOk("output_dir")
	if !ok {
		return
	}
	for _, pat := range []string{"*.raw", "*.qcow2", "*.iso", "vars.fd", "handover.zero", "screen-now*", "config-*"} {
		matches, _ := filepath.Glob(filepath.Join(out.(string), pat))
		for _, m := range matches {
			_ = os.RemoveAll(m)
		}
	}
}

// stepImportDisk flattens the sealed disk to raw and imports it into meda.
type stepImportDisk struct {
	imported string
}

func (s *stepImportDisk) Run(ctx context.Context, state multistep.StateBag) multistep.StepAction {
	c := state.Get("iso_config").(*ISOConfig)
	ui := state.Get("ui").(packer.Ui)
	raw := filepath.Join(state.Get("output_dir").(string), "disk.raw")
	t0 := time.Now()
	if err := runLogged(ctx, ui, c.QemuImgBinary, "convert", "-O", "raw", state.Get("sealed_disk").(string), raw); err != nil {
		return halt(state, err)
	}
	ui.Say(fmt.Sprintf("Flattened the sealed disk in %s", time.Since(t0).Round(time.Second)))
	if err := runLogged(ctx, ui, c.MedaBinary, importArgs(c, raw)...); err != nil {
		return halt(state, fmt.Errorf("import into meda: %w", err))
	}
	_ = os.Remove(raw)
	s.imported = c.OutputImageName + ":" + c.OutputTag
	state.Put("image_name", s.imported)
	return multistep.ActionContinue
}

func importArgs(c *ISOConfig, raw string) []string {
	return []string{"create-image", c.OutputImageName, "--tag", c.OutputTag, "--from-disk", raw, "--os", c.GuestOS}
}

// Cleanup removes the imported image when the build did not finish.
func (s *stepImportDisk) Cleanup(state multistep.StateBag) {
	_, cancelled := state.GetOk(multistep.StateCancelled)
	_, halted := state.GetOk(multistep.StateHalted)
	if s.imported == "" || (!cancelled && !halted) {
		return
	}
	c := state.Get("iso_config").(*ISOConfig)
	ui := state.Get("ui").(packer.Ui)
	ui.Say("Removing the imported image " + s.imported)
	if b, err := exec.Command(c.MedaBinary, "rmi", s.imported, "--force").CombinedOutput(); err != nil {
		ui.Error(fmt.Sprintf("meda rmi %s: %v: %s", s.imported, err, b))
	}
}

// stepSmokeBoot boots the imported image under meda and waits until the
// guest reports it is ready, failing fast when its console is silent.
type stepSmokeBoot struct {
	vm string
}

func smokeRunArgs(c *ISOConfig, image, vm string) []string {
	args := []string{"--json", "run", image, "--name", vm, "--memory", c.Memory, "--cpus", strconv.Itoa(c.CPUs)}
	if c.WindowsAutologon {
		args = append(args, "--windows-autologon")
	}
	return args
}

func (s *stepSmokeBoot) Run(ctx context.Context, state multistep.StateBag) multistep.StepAction {
	c := state.Get("iso_config").(*ISOConfig)
	ui := state.Get("ui").(packer.Ui)
	vm := state.Get("vm_name").(string)
	image := state.Get("image_name").(string)

	args := smokeRunArgs(c, image, vm)
	ui.Say(fmt.Sprintf("Booting %s under meda: %s %s", image, c.MedaBinary, strings.Join(args, " ")))
	s.vm = vm
	stdout, err := captureStdout(ctx, 10*time.Second, c.MedaBinary, args...)
	if err != nil {
		return halt(state, fmt.Errorf("meda run: %w: %s", err, stdout))
	}
	host, err := runHost(stdout)
	if err != nil {
		return halt(state, err)
	}
	state.Put("vm_ip", host)
	state.Put("instance_ip", host)
	c.Comm.SSHHost = host
	ui.Say(fmt.Sprintf("VM %s is at %s", vm, host))
	logPath := filepath.Join(c.MedaVMDir, vm, "ch.log")
	pidPath := filepath.Join(c.MedaVMDir, vm, "pid")
	start := time.Now()
	w := newBootWatch(start, bootLimits{FirstOutput: c.BootStallTimeout, Stall: c.BootStallTimeout, Budget: c.BootTimeout})
	seen, lastReport := 0, start
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return halt(state, ctx.Err())
		case now := <-tick.C:
			serial, _ := os.ReadFile(logPath)
			for _, l := range newLines(serial, &seen) {
				ui.Say(fmt.Sprintf("[%s serial] %s", vm, l))
			}
			if !processAlive(pidPath) {
				return halt(state, fmt.Errorf("cloud-hypervisor of %s exited; last serial lines:\n%s", vm, lastLines(logPath, 40)))
			}
			disk := allocatedBytes(filepath.Join(c.MedaVMDir, vm, "rootfs.qcow2"), filepath.Join(c.MedaVMDir, vm, "rootfs.raw"))
			ready, err := w.Observe(now, bootSample{Serial: string(serial), DiskBytes: disk, SSHPortOpen: tcpOpen(host, c.Comm.SSHPort)})
			if err != nil {
				return halt(state, fmt.Errorf("smoke boot of %s: %w; last serial lines:\n%s", vm, err, lastLines(logPath, 40)))
			}
			if ready {
				ui.Say(fmt.Sprintf("sshd answers after %s", now.Sub(start).Round(time.Second)))
				return multistep.ActionContinue
			}
			if now.Sub(lastReport) >= 30*time.Second {
				ui.Say(fmt.Sprintf("Smoke boot: %s elapsed, root disk %d MiB written, last progress %s ago",
					now.Sub(start).Round(time.Second), disk>>20, now.Sub(w.lastChange).Round(time.Second)))
				lastReport = now
			}
		}
	}
}

// captureStdout runs a command and returns its stdout; stderr goes to the
// build log. It stops reading waitDelay after the command exits, since a
// VM process meda starts may keep a copy of meda's stdout open.
func captureStdout(ctx context.Context, waitDelay time.Duration, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = os.Stderr
	cmd.WaitDelay = waitDelay
	err := cmd.Run()
	if errors.Is(err, exec.ErrWaitDelay) {
		err = nil // exited 0; only the leftover pipe was cut
	}
	return stdout.String(), err
}

// allocatedBytes returns the disk space used by the first existing file.
func allocatedBytes(paths ...string) int64 {
	for _, p := range paths {
		var st syscall.Stat_t
		if syscall.Stat(p, &st) == nil {
			return st.Blocks * 512
		}
	}
	return 0
}

// tcpOpen reports whether host:port accepts a TCP connection.
func tcpOpen(host string, port int) bool {
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(host, strconv.Itoa(port)), 2*time.Second)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

func processAlive(pidFile string) bool {
	b, err := os.ReadFile(pidFile)
	if err != nil {
		return true // meda has not written it yet
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		return true
	}
	return syscall.Kill(pid, 0) == nil || syscall.Kill(pid, 0) == syscall.EPERM
}

func (s *stepSmokeBoot) Cleanup(state multistep.StateBag) {
	if s.vm == "" {
		return
	}
	if _, done := state.GetOk("smoke_vm_deleted"); done {
		return
	}
	deleteSmokeVM(state, s.vm)
}

func deleteSmokeVM(state multistep.StateBag, vm string) {
	c := state.Get("iso_config").(*ISOConfig)
	ui := state.Get("ui").(packer.Ui)
	if out, ok := state.GetOk("output_dir"); ok {
		// Keep the VM's serial log; meda delete removes its directory.
		dst := filepath.Join(out.(string), "smoke-serial.log")
		_ = os.Remove(dst)
		if err := copyFile(filepath.Join(c.MedaVMDir, vm, "ch.log"), dst); err == nil {
			ui.Say("Serial log of " + vm + " kept in " + dst)
		}
	}
	ui.Say("Deleting VM " + vm)
	if b, err := exec.Command(c.MedaBinary, "delete", vm).CombinedOutput(); err != nil {
		ui.Error(fmt.Sprintf("meda delete %s: %v: %s", vm, err, b))
		return
	}
	state.Put("smoke_vm_deleted", true)
}

// stepDeleteSmokeVM deletes the smoke-boot VM before the push.
type stepDeleteSmokeVM struct{}

func (s *stepDeleteSmokeVM) Run(_ context.Context, state multistep.StateBag) multistep.StepAction {
	deleteSmokeVM(state, state.Get("vm_name").(string))
	return multistep.ActionContinue
}

func (s *stepDeleteSmokeVM) Cleanup(multistep.StateBag) {}
