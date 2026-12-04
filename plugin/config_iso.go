//go:generate packer-sdc mapstructure-to-hcl2 -type ISOConfig,FileDownload,StageConfig

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"time"

	"github.com/hashicorp/hcl/v2/hcldec"
	"github.com/hashicorp/packer-plugin-sdk/template/config"
)

// ISOConfig configures the meda-iso source: install an OS from ISO images
// under QEMU in stages, import the sealed disk into meda, boot it once
// under meda over SSH, and push it.
type ISOConfig struct {
	Config `mapstructure:",squash"`

	QemuBinary    string `mapstructure:"qemu_binary"`
	QemuImgBinary string `mapstructure:"qemu_img_binary"`
	// genisoimage, to write each stage's config CD.
	ISOToolBinary string `mapstructure:"iso_tool_binary"`
	OVMFCode      string `mapstructure:"ovmf_code" required:"true"`
	OVMFVars      string `mapstructure:"ovmf_vars" required:"true"`
	// Stage disks, serial logs and failure screenshots go here.
	OutputDir string `mapstructure:"output_directory"`
	// Fail a stage when the build VM shows no progress for this long.
	StallTimeout time.Duration `mapstructure:"stall_timeout"`

	// ISO images attached as CD-ROMs, by name, in the stages that list them.
	Media []FileDownload `mapstructure:"install_media"`
	// Local files copied to every stage's config CD.
	ConfigFiles []string `mapstructure:"config_files"`
	// Downloads copied to every stage's config CD under their name.
	ConfigDownloads []FileDownload `mapstructure:"config_download"`
	// Small text files (name = content) written to every config CD.
	ConfigValues map[string]string `mapstructure:"config_values"`
	// Answer file put on the config CD of stages with
	// include_answer_file. @ADMIN_PASSWORD@ becomes a random one-time
	// password; @KEY@ becomes answer_file_vars["KEY"].
	AnswerFile     string            `mapstructure:"answer_file"`
	AnswerFileVars map[string]string `mapstructure:"answer_file_vars"`
	Stages         []StageConfig     `mapstructure:"stage"`

	// Guest OS of the disk, passed to `meda create-image --os`.
	GuestOS string `mapstructure:"guest_os"`
	// Smoke boot under meda: total budget until the guest's sshd answers,
	// and the longest time with neither serial output nor disk writes.
	BootTimeout      time.Duration `mapstructure:"boot_timeout"`
	BootStallTimeout time.Duration `mapstructure:"boot_stall_timeout"`
	// Boot the smoke-test VM with `meda run --windows-autologon`
	// (console auto-logon of cirun, for interactive runners).
	WindowsAutologon bool `mapstructure:"windows_autologon"`
	// meda's VM directory, where the smoke-boot VM's serial log lives.
	MedaVMDir string `mapstructure:"meda_vm_dir"`
}

// FileDownload is one pinned download.
type FileDownload struct {
	Name     string `mapstructure:"name" required:"true"`
	URL      string `mapstructure:"url" required:"true"`
	Checksum string `mapstructure:"checksum" required:"true"`
}

// StageConfig is one boot of the build VM. The stage ends when the guest
// prints "meda-setup: <marker>" and powers off.
type StageConfig struct {
	Name   string `mapstructure:"name" required:"true"`
	Marker string `mapstructure:"marker" required:"true"`
	// install_media names attached to this stage.
	Media             []string      `mapstructure:"media"`
	IncludeAnswerFile bool          `mapstructure:"include_answer_file"`
	PressEnter        bool          `mapstructure:"press_enter"`
	StartTimeout      time.Duration `mapstructure:"start_timeout"`
	Timeout           time.Duration `mapstructure:"timeout"`
}

var pinnedChecksum = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

func (c *ISOConfig) ConfigSpec() hcldec.ObjectSpec { return c.FlatMapstructure().HCL2Spec() }

func (c *ISOConfig) Prepare(raws ...interface{}) error {
	if err := config.Decode(c, &config.DecodeOpts{
		Interpolate:        true,
		InterpolateContext: &c.ctx,
	}, raws...); err != nil {
		return err
	}
	c.applyDefaults()
	if c.QemuBinary == "" {
		c.QemuBinary = "qemu-system-x86_64"
	}
	if c.QemuImgBinary == "" {
		c.QemuImgBinary = "qemu-img"
	}
	if c.ISOToolBinary == "" {
		c.ISOToolBinary = "genisoimage"
	}
	if c.OutputDir == "" {
		c.OutputDir = "output-" + c.PackerBuildName
	}
	if c.StallTimeout == 0 {
		c.StallTimeout = 90 * time.Second
	}
	if c.BootTimeout == 0 {
		c.BootTimeout = 20 * time.Minute
	}
	if c.BootStallTimeout == 0 {
		c.BootStallTimeout = 120 * time.Second
	}
	if c.MedaVMDir == "" {
		c.MedaVMDir = os.Getenv("MEDA_VM_DIR")
	}
	if c.MedaVMDir == "" {
		home, _ := os.UserHomeDir()
		c.MedaVMDir = filepath.Join(home, ".meda", "vms")
	}
	if c.DiskSize == "10G" { // the meda-vm default is too small to install an OS
		c.DiskSize = "40G"
	}
	for i := range c.Stages {
		if c.Stages[i].StartTimeout == 0 {
			c.Stages[i].StartTimeout = 5 * time.Minute
		}
		if c.Stages[i].Timeout == 0 {
			c.Stages[i].Timeout = 30 * time.Minute
		}
	}

	errs := c.validateCommon()
	if c.BaseImage != "" {
		errs = append(errs, fmt.Errorf("base_image is not used by meda-iso: it installs its own base from install_media"))
	}
	for _, bin := range []string{c.QemuBinary, c.QemuImgBinary} {
		if _, err := exec.LookPath(bin); err != nil {
			errs = append(errs, fmt.Errorf("%s not found", bin))
		}
	}
	if c.OVMFCode == "" || c.OVMFVars == "" {
		errs = append(errs, fmt.Errorf("ovmf_code and ovmf_vars are required"))
	}
	if c.GuestOS == "" {
		errs = append(errs, fmt.Errorf("guest_os is required"))
	}

	media := map[string]bool{}
	for _, d := range c.Media {
		errs = append(errs, d.validate()...)
		media[d.Name] = true
	}
	onCD := map[string]bool{}
	addCD := func(name string) {
		if onCD[name] {
			errs = append(errs, fmt.Errorf("%q is on the config CD twice", name))
		}
		onCD[name] = true
	}
	for _, f := range c.ConfigFiles {
		addCD(filepath.Base(f))
	}
	for _, d := range c.ConfigDownloads {
		errs = append(errs, d.validate()...)
		addCD(d.Name)
	}
	for name := range c.ConfigValues {
		addCD(name)
	}

	if len(c.Stages) == 0 {
		errs = append(errs, fmt.Errorf("at least one stage is required"))
	}
	for _, s := range c.Stages {
		if s.Marker == "" {
			errs = append(errs, fmt.Errorf("stage %q: marker is required", s.Name))
		}
		for _, m := range s.Media {
			if !media[m] {
				errs = append(errs, fmt.Errorf("stage %q: unknown install_media %q", s.Name, m))
			}
		}
		if s.IncludeAnswerFile && c.AnswerFile == "" {
			errs = append(errs, fmt.Errorf("stage %q: include_answer_file needs answer_file", s.Name))
		}
	}

	if len(errs) > 0 {
		return fmt.Errorf("validation errors: %v", errs)
	}
	return nil
}

func (d FileDownload) validate() []error {
	var errs []error
	if d.Name == "" || d.URL == "" {
		errs = append(errs, fmt.Errorf("every download needs a name and a url"))
	}
	if !pinnedChecksum.MatchString(d.Checksum) {
		errs = append(errs, fmt.Errorf("%s: checksum must be sha256:<64 hex digits>", d.Name))
	}
	return errs
}
