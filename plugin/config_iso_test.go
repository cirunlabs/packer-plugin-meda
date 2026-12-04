package main

import (
	"strings"
	"testing"
)

const goodSHA = "sha256:d0ef4502e350e3c6c53c15b1b3020d38a5ded011bf04998e950720ac8579b23d"

// validISO returns raw config for a meda-iso source that Prepare accepts.
func validISO() map[string]any {
	return map[string]any{
		"meda_binary":       "true", // any binary on PATH
		"qemu_binary":       "true",
		"qemu_img_binary":   "true",
		"vm_name":           "win",
		"output_image_name": "windows-server",
		"ovmf_code":         "/usr/share/OVMF/OVMF_CODE_4M.fd",
		"ovmf_vars":         "/usr/share/OVMF/OVMF_VARS_4M.fd",
		"guest_os":          "windows",
		"install_media": []map[string]any{
			{"name": "windows", "url": "file:///iso/win.iso", "checksum": goodSHA},
		},
		"stage": []map[string]any{
			{"name": "prepare", "marker": "checkpoint: installed", "media": []string{"windows"}},
		},
	}
}

func prepareISO(t *testing.T, mutate func(map[string]any)) error {
	t.Helper()
	raw := validISO()
	if mutate != nil {
		mutate(raw)
	}
	var c ISOConfig
	return c.Prepare(raw)
}

func TestISOConfigAcceptsAMinimalTemplate(t *testing.T) {
	if err := prepareISO(t, nil); err != nil {
		t.Fatal(err)
	}
}

func TestISOConfigRequiresPinnedDownloads(t *testing.T) {
	for _, sum := range []string{"", "none", "md5:0123456789abcdef0123456789abcdef", "sha256:abc"} {
		err := prepareISO(t, func(r map[string]any) {
			r["config_download"] = []map[string]any{{"name": "a.msi", "url": "https://example.com/a.msi", "checksum": sum}}
		})
		if err == nil || !strings.Contains(err.Error(), "a.msi: checksum must be sha256:<64 hex digits>") {
			t.Fatalf("checksum %q: want a pinning error, got %v", sum, err)
		}
	}
}

func TestISOConfigRejectsUnknownStageMedia(t *testing.T) {
	err := prepareISO(t, func(r map[string]any) {
		r["stage"] = []map[string]any{{"name": "prepare", "marker": "m", "media": []string{"drivers"}}}
	})
	if err == nil || !strings.Contains(err.Error(), `stage "prepare": unknown install_media "drivers"`) {
		t.Fatalf("got %v", err)
	}
}

func TestISOConfigNeedsStagesWithMarkers(t *testing.T) {
	err := prepareISO(t, func(r map[string]any) { delete(r, "stage") })
	if err == nil || !strings.Contains(err.Error(), "at least one stage") {
		t.Fatalf("got %v", err)
	}
	err = prepareISO(t, func(r map[string]any) {
		r["stage"] = []map[string]any{{"name": "prepare"}}
	})
	if err == nil || !strings.Contains(err.Error(), `stage "prepare": marker is required`) {
		t.Fatalf("got %v", err)
	}
}

func TestISOConfigRefusesBaseImage(t *testing.T) {
	err := prepareISO(t, func(r map[string]any) { r["base_image"] = "ubuntu:latest" })
	if err == nil || !strings.Contains(err.Error(), "base_image") {
		t.Fatalf("meda-iso builds its own base; got %v", err)
	}
}

func TestISOConfigRejectsDuplicateConfigCDNames(t *testing.T) {
	err := prepareISO(t, func(r map[string]any) {
		r["config_download"] = []map[string]any{
			{"name": "go.zip", "url": "https://example.com/1", "checksum": goodSHA},
			{"name": "go.zip", "url": "https://example.com/2", "checksum": goodSHA},
		}
	})
	if err == nil || !strings.Contains(err.Error(), `"go.zip" is on the config CD twice`) {
		t.Fatalf("got %v", err)
	}
}
