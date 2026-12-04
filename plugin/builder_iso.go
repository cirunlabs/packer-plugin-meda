package main

import (
	"context"
	"fmt"
	"net/url"
	"time"

	"github.com/hashicorp/hcl/v2/hcldec"
	"github.com/hashicorp/packer-plugin-sdk/communicator"
	"github.com/hashicorp/packer-plugin-sdk/multistep"
	"github.com/hashicorp/packer-plugin-sdk/multistep/commonsteps"
	"github.com/hashicorp/packer-plugin-sdk/packer"
	"golang.org/x/crypto/ssh"
)

// ISOBuilder is the meda-iso source: install an OS from ISO images under
// QEMU, import the sealed disk into meda, boot it once under meda to check
// it comes up over SSH (provisioners run against that VM as checks), then
// push the sealed disk. The booted VM is never captured: its first boot
// adds a user and an SSH key that must not end up in the image.
type ISOBuilder struct {
	config ISOConfig
	runner multistep.Runner
}

func (b *ISOBuilder) ConfigSpec() hcldec.ObjectSpec { return b.config.ConfigSpec() }

func (b *ISOBuilder) Prepare(raws ...interface{}) ([]string, []string, error) {
	if err := b.config.Prepare(raws...); err != nil {
		return nil, nil, err
	}
	return []string{"MedaVMName", "MedaVMIP"}, nil, nil
}

func (b *ISOBuilder) Run(ctx context.Context, ui packer.Ui, hook packer.Hook) (packer.Artifact, error) {
	c := &b.config
	state := new(multistep.BasicStateBag)
	state.Put("iso_config", c)
	state.Put("config", &c.Config) // for the steps shared with meda-vm
	state.Put("hook", hook)
	state.Put("ui", ui)
	state.Put("vm_name", fmt.Sprintf("packer-%s-%d", c.VMName, time.Now().Unix()))

	var steps []multistep.Step
	for _, d := range append(append([]FileDownload{}, c.Media...), c.ConfigDownloads...) {
		steps = append(steps, &commonsteps.StepDownload{
			Checksum:    d.Checksum,
			Description: d.Name,
			ResultKey:   downloadKey(d.Name),
			Url:         []string{downloadURL(d.URL)},
		})
	}
	steps = append(steps,
		&stepInstallStages{},
		&stepImportDisk{},
		&stepSmokeBoot{},
		&communicator.StepConnect{
			Config: &c.Comm,
			Host: func(s multistep.StateBag) (string, error) {
				return s.Get("vm_ip").(string), nil
			},
			SSHConfig: func(s multistep.StateBag) (*ssh.ClientConfig, error) {
				sc, err := c.Comm.SSHConfigFunc()(s)
				if err != nil {
					return nil, err
				}
				// A throwaway VM on a private address.
				sc.HostKeyCallback = ssh.InsecureIgnoreHostKey()
				return sc, nil
			},
		},
		&commonsteps.StepProvision{},
		&stepDeleteSmokeVM{},
		&stepPushImage{},
	)

	b.runner = commonsteps.NewRunner(steps, c.PackerConfig, ui)
	b.runner.Run(ctx, state)

	if err, ok := state.GetOk("error"); ok {
		return nil, err.(error)
	}
	if _, ok := state.GetOk(multistep.StateCancelled); ok {
		return nil, fmt.Errorf("build was cancelled")
	}
	if _, ok := state.GetOk(multistep.StateHalted); ok {
		return nil, fmt.Errorf("build was halted")
	}
	pushed, _ := state.GetOk("pushed_image")
	pushedStr, _ := pushed.(string)
	return &Artifact{
		ImageName:   state.Get("image_name").(string),
		PushedImage: pushedStr,
		Config:      &c.Config,
	}, nil
}

func downloadKey(name string) string { return "download:" + name }

// downloadURL asks Packer's downloader to keep archives whole: it would
// otherwise unpack a .zip, and the guest scripts want the zip itself.
func downloadURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	q := u.Query()
	q.Set("archive", "false")
	u.RawQuery = q.Encode()
	return u.String()
}
