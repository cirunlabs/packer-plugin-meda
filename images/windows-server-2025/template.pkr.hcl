# Windows Server 2025 (Evaluation, Server Core) image for meda.
#
# The meda-iso source installs Windows from the ISO under QEMU + OVMF in
# three stages (prepare, configure, seal), each one a boot that ends when
# files/meda-setup.ps1 prints its marker and powers off. It then imports
# the sealed disk into meda (`create-image --from-disk --os windows`),
# boots it once under meda and runs files/verify.ps1 over SSH, deletes
# that VM and pushes the sealed disk.
#
# files/autounattend.xml, meda-setup.ps1 and cloudbase-init.conf come
# from meda's scripts/windows at commit
# a114515aae8831f3f10a316023a4a50f88a59c7c, with the pins below. One
# change in meda-setup.ps1's seal stage: COM1 goes back to EMS/SAC (as on
# the earlier hand-built image) and sshd's host keys are removed right
# before sysprep, so each VM makes its own.
#
# Needs: KVM, qemu-system-x86_64, qemu-img, genisoimage, OVMF, and meda
# v0.6.0 or newer (Windows guest support: create-image --from-disk --os).

variable "image_name" {
  type    = string
  default = "meda-windows-server-2025"
}

variable "image_tag" {
  type        = string
  default     = "dev"
  description = "Tag for the output image; CI uses eval-<UTC date>"
}

variable "registry" {
  type    = string
  default = "ghcr.io"
}

variable "organization" {
  type    = string
  default = env("GITHUB_REPOSITORY_OWNER") != "" ? env("GITHUB_REPOSITORY_OWNER") : "cirunlabs"
}

variable "push_enabled" {
  type    = bool
  default = true
}

variable "meda_binary_path" {
  type    = string
  default = env("MEDA_BINARY_PATH") != "" ? env("MEDA_BINARY_PATH") : "meda"
}

variable "output_directory" {
  type    = string
  default = "output-windows-server-2025"
}

# meda writes its SSH key under $HOME/.meda/ssh at bootstrap.
variable "meda_home" {
  type    = string
  default = env("HOME")
}

variable "ovmf_code" {
  type    = string
  default = "/usr/share/OVMF/OVMF_CODE_4M.fd"
}

variable "ovmf_vars" {
  type    = string
  default = "/usr/share/OVMF/OVMF_VARS_4M.fd"
}

variable "cpus" {
  type    = number
  default = 4
}

variable "memory" {
  type    = string
  default = "8G"
}

# Time from boot until meda-setup.ps1 starts in the first stage: Windows
# Setup copies and expands the image and reboots twice before that.
variable "install_timeout" {
  type    = string
  default = "60m"
}

# Smoke boot under meda: budget until the guest reports ready.
variable "boot_timeout" {
  type    = string
  default = "20m"
}

# --- Pinned inputs ----------------------------------------------------------
# Neither Microsoft nor virtio-win publishes a sha256 for these ISOs; the
# values were computed from the files the official URLs served. A
# *_url variable may point at a local copy (file:///...); the checksum is
# verified either way.
variable "windows_iso_url" {
  type    = string
  default = "https://go.microsoft.com/fwlink/?linkid=2293312&clcid=0x409&culture=en-us&country=us"
}
variable "virtio_iso_url" {
  type    = string
  default = "https://fedorapeople.org/groups/virt/virtio-win/direct-downloads/archive-virtio/virtio-win-0.1.302-1/virtio-win-0.1.302.iso"
}
variable "cloudbase_init_url" {
  type    = string
  default = "https://github.com/cloudbase/cloudbase-init/releases/download/1.1.9/CloudbaseInitSetup_1_1_9_x64.msi"
}
variable "git_url" {
  type    = string
  default = "https://github.com/git-for-windows/git/releases/download/v2.56.1.windows.1/PortableGit-2.56.1-64-bit.7z.exe"
}
variable "pwsh_url" {
  type    = string
  default = "https://github.com/PowerShell/PowerShell/releases/download/v7.7.0/PowerShell-7.7.0-win-x64.zip"
}
variable "zstd_url" {
  type    = string
  default = "https://github.com/facebook/zstd/releases/download/v1.5.7/zstd-v1.5.7-win64.zip"
}
variable "curl_url" {
  type    = string
  default = "https://curl.se/windows/dl-8.23.0_10/curl-8.23.0_10-win64-mingw.zip"
}
variable "go_url" {
  type    = string
  default = "https://go.dev/dl/go1.26.11.windows-amd64.zip"
}
variable "runner_url" {
  type    = string
  default = "https://github.com/actions/runner/releases/download/v2.338.2/actions-runner-win-x64-2.338.2.zip"
}

locals {
  go_version     = "1.26.11"
  runner_version = "2.338.2"
  win_drv        = "2k25" # virtio-win driver directory for Server 2025
}

source "meda-iso" "windows-server-2025" {
  vm_name          = "windows-server-2025"
  meda_binary      = var.meda_binary_path
  cpus             = var.cpus
  memory           = var.memory
  disk_size        = "40G"
  ovmf_code        = var.ovmf_code
  ovmf_vars        = var.ovmf_vars
  output_directory = var.output_directory
  guest_os         = "windows"

  install_media {
    name     = "windows"
    url      = var.windows_iso_url
    checksum = "sha256:d0ef4502e350e3c6c53c15b1b3020d38a5ded011bf04998e950720ac8579b23d"
  }
  install_media {
    name     = "virtio-win"
    url      = var.virtio_iso_url
    checksum = "sha256:303f7ae40dad495d6ae474fdc571df58958a4dbc5c37a522d80f9a203867949d"
  }

  # The config CD of every stage; names are the ones meda-setup.ps1 reads.
  config_files = [
    "${path.root}/files/meda-setup.ps1",
    "${path.root}/files/cloudbase-init.conf",
  ]
  config_download {
    name     = "CloudbaseInitSetup_x64.msi"
    url      = var.cloudbase_init_url
    checksum = "sha256:ffbf80515a7311ed00800276a6af7aab23b41d7acf13e79ce3d2d56844f638f7"
  }
  config_download {
    name     = "PortableGit-64-bit.7z.exe"
    url      = var.git_url
    checksum = "sha256:9dd04a608ceb5f6ab32a73709e0ecb159d211da71b697c45ff81f6dd0c6b49c7"
  }
  config_download {
    name     = "PowerShell-win-x64.zip"
    url      = var.pwsh_url
    checksum = "sha256:7c74e03b20a75b59715847439d046a6214b1863ee79b187872980f139bb4a05f"
  }
  config_download {
    name     = "zstd-win64.zip"
    url      = var.zstd_url
    checksum = "sha256:acb4e8111511749dc7a3ebedca9b04190e37a17afeb73f55d4425dbf0b90fad9"
  }
  config_download {
    name     = "curl-win64.zip"
    url      = var.curl_url
    checksum = "sha256:7157104332c15c80edba0359446584cb317c63f4c3cf5e569b76ecad5aa0e197"
  }
  config_download {
    name     = "go.zip"
    url      = var.go_url
    checksum = "sha256:71ae086f0137e665f855a811cc119152b6a783e0bbc1b906e709f46d80141eb0"
  }
  config_download {
    name     = "actions-runner.zip"
    url      = var.runner_url
    checksum = "sha256:a1f17aa987fc8158bc7521d284912267a0d01b7c2c4684b33c86783b5e8221cc"
  }
  config_values = {
    "go-version.txt"     = local.go_version
    "runner-version.txt" = local.runner_version
    "win-drv.txt"        = local.win_drv
  }

  answer_file      = "${path.root}/files/autounattend.xml"
  answer_file_vars = { WIN_DRV = local.win_drv }

  # Budgets as in meda's test-on-kvm-host.sh. A stage also fails as soon
  # as it shows no progress for stall_timeout.
  stall_timeout = "90s"
  stage {
    name                = "prepare"
    marker              = "checkpoint: installed"
    media               = ["windows", "virtio-win"]
    include_answer_file = true
    press_enter         = true
    start_timeout       = var.install_timeout
    timeout             = "5m"
  }
  stage {
    name          = "configure"
    marker        = "checkpoint: configured"
    media         = ["virtio-win"]
    start_timeout = "5m"
    timeout       = "30m"
  }
  stage {
    name          = "seal"
    marker        = "sysprep: resealed"
    start_timeout = "5m"
    timeout       = "20m"
  }

  # Smoke boot under meda: wait until sshd answers, failing when neither
  # the serial console nor the root disk changes for boot_stall_timeout;
  # then log in as cirun with meda's key and run files/verify.ps1.
  boot_timeout       = var.boot_timeout
  boot_stall_timeout = "120s"

  ssh_username         = "cirun"
  ssh_private_key_file = "${var.meda_home}/.meda/ssh/id_ed25519"
  ssh_timeout          = "2m"

  output_image_name = var.image_name
  output_tag        = var.image_tag
  registry          = var.registry
  organization      = var.organization
  push_to_registry  = var.push_enabled
}

build {
  name    = "windows-server-2025"
  sources = ["source.meda-iso.windows-server-2025"]

  provisioner "powershell" {
    script = "${path.root}/files/verify.ps1"
  }

  # From the build host: sshd is the only service reachable on the VM's
  # address (RDP, WinRM and SMB listen inside but the firewall closes them).
  provisioner "shell-local" {
    inline = [
      "set -u; host='${build.Host}'; bad=0",
      "timeout 5 bash -c \"exec 3<>/dev/tcp/$host/22\" || { echo \"FAIL tcp 22 not reachable\"; bad=1; }",
      "for p in 135 445 3389 5985 5986; do if timeout 5 bash -c \"exec 3<>/dev/tcp/$host/$p\" 2>/dev/null; then echo \"FAIL tcp $p reachable\"; bad=1; else echo \"ok   tcp $p closed\"; fi; done",
      "exit $bad",
    ]
  }

  post-processor "manifest" {
    output     = "manifest.json"
    strip_path = true
    custom_data = {
      image_name = var.image_name
      image_tag  = var.image_tag
      build_time = timestamp()
    }
  }
}
