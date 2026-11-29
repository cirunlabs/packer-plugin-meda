variable "image_tag" {
  type        = string
  default     = "latest"
  description = "Tag for the output image"
}

variable "registry" {
  type        = string
  default     = "ghcr.io"
  description = "Container registry to push to"
}

variable "organization" {
  type        = string
  default     = env("GITHUB_REPOSITORY_OWNER") != "" ? env("GITHUB_REPOSITORY_OWNER") : "cirunlabs"
  description = "Registry organization/namespace"
}

variable "push_enabled" {
  type        = bool
  default     = true
  description = "Whether to push the image to registry"
}

variable "dry_run" {
  type        = bool
  default     = false
  description = "Dry run mode"
}

variable "meda_binary_path" {
  type        = string
  default     = env("MEDA_BINARY_PATH") != "" ? env("MEDA_BINARY_PATH") : "meda"
  description = "Path to the meda binary to use"
}

# GitHub Actions runner baked into the image. Bump the version and both
# checksums together, from https://github.com/actions/runner/releases.
variable "runner_version" {
  type        = string
  default     = "2.338.2"
  description = "GitHub Actions runner version to install"
}

variable "runner_sha256_x64" {
  type        = string
  default     = "baebf204307bac6193480852732f0aba2ae97b6c5597c244f4d5558390147c40"
  description = "sha256 of actions-runner-linux-x64-<runner_version>.tar.gz"
}

variable "runner_sha256_arm64" {
  type        = string
  default     = "670adb2f268fe21dcbb58b3db0e0aa9d5b3bddfe2c651481336e561ff86de945"
  description = "sha256 of actions-runner-linux-arm64-<runner_version>.tar.gz"
}

source "meda-vm" "ubuntu-base" {
  # VM configuration
  vm_name    = "ubuntu-base-build"
  base_image = "ubuntu-base:latest"
  memory     = "2G"
  cpus       = 4
  disk_size  = "10G"

  # Output configuration
  output_image_name = "ubuntu"
  output_tag        = var.image_tag
  registry          = var.registry
  organization      = var.organization

  # Push configuration
  push_to_registry = var.push_enabled
  dry_run          = var.dry_run

  # Use meda binary
  meda_binary = var.meda_binary_path

  # SSH configuration
  ssh_username = "cirun"
  ssh_password = "cirun"
  ssh_timeout  = "3m"
  ssh_port     = 22
}

build {
  name    = "ubuntu-base"
  sources = ["source.meda-vm.ubuntu-base"]

  # Wait for cloud-init to complete
  provisioner "shell" {
    inline = [
      "echo 'Waiting for cloud-init to complete...'",
      "cloud-init status --wait",
      "echo 'Cloud-init completed'"
    ]
  }

  # Install jq
  provisioner "shell" {
    inline = [
      "sudo systemctl mask --now unattended-upgrades.service apt-daily.timer apt-daily-upgrade.timer apt-daily.service apt-daily-upgrade.service",
      "sudo apt-get update",
      "sudo apt-get install -y jq build-essential"
    ]
  }

  # Create admin user with passwordless sudo
  provisioner "shell" {
    inline = [
      "echo 'Creating admin user...'",
      "sudo useradd -m -s /bin/bash -g admin admin",
      "echo 'admin:admin' | sudo chpasswd",
      "sudo usermod -aG sudo admin",
      "echo 'admin ALL=(ALL) NOPASSWD:ALL' | sudo tee /etc/sudoers.d/admin",
      "sudo chmod 0440 /etc/sudoers.d/admin",
      "echo 'Admin user created with passwordless sudo'"
    ]
  }

  # System updates
  provisioner "shell" {
    inline = [
      "echo 'Upgrading system packages...'",
      "sudo DEBIAN_FRONTEND=noninteractive apt-get upgrade -y",
      "df -h"
    ]
  }

  # Install Docker
  provisioner "shell" {
    inline = [
      "echo 'Installing Docker...'",
      "sudo apt-get update",
      "sudo apt-get install -y ca-certificates curl gnupg",
      "sudo install -m 0755 -d /etc/apt/keyrings",
      "curl -fsSL https://download.docker.com/linux/ubuntu/gpg | sudo gpg --dearmor -o /etc/apt/keyrings/docker.gpg",
      "sudo chmod a+r /etc/apt/keyrings/docker.gpg",
      "echo \"deb [arch=$(dpkg --print-architecture) signed-by=/etc/apt/keyrings/docker.gpg] https://download.docker.com/linux/ubuntu $(. /etc/os-release && echo $VERSION_CODENAME) stable\" | sudo tee /etc/apt/sources.list.d/docker.list > /dev/null",
      "sudo apt-get update",
      "sudo apt-get install -y docker-ce docker-ce-cli containerd.io docker-buildx-plugin docker-compose-plugin"
    ]
  }

  # Configure Docker
  provisioner "shell" {
    inline = [
      "echo 'Configuring Docker...'",
      "sudo systemctl enable docker",
      "sudo systemctl enable containerd",
      "sudo usermod -aG docker cirun",
      "sudo usermod -aG docker admin",
      "sudo mkdir -p /etc/docker",
      "echo '{\"log-driver\": \"json-file\", \"log-opts\": {\"max-size\": \"10m\", \"max-file\": \"3\"}}' | sudo tee /etc/docker/daemon.json"
    ]
  }

  # Bake the GitHub Actions runner (unregistered) so jobs skip the download.
  provisioner "shell" {
    script          = "${path.root}/../scripts/install-actions-runner.sh"
    execute_command = "chmod +x {{ .Path }}; sudo env {{ .Vars }} {{ .Path }}"
    environment_vars = [
      "RUNNER_VERSION=${var.runner_version}",
      "RUNNER_SHA256_X64=${var.runner_sha256_x64}",
      "RUNNER_SHA256_ARM64=${var.runner_sha256_arm64}",
    ]
  }

  # Cleanup and preparation for image creation
  provisioner "shell" {
    inline = [
      "echo 'Cleaning up for image creation...'",
      "sudo apt-get autoremove -y",
      "sudo apt-get autoclean",
      "sudo apt-get clean",
      "echo 'Base image cleanup completed' > /tmp/cleanup-status.txt",
      "sudo rm -rf /var/lib/apt/lists/*",
      "sudo rm -rf /tmp/* /var/tmp/*",
      "sudo rm -rf /var/cache/apt/archives/*",
      "sudo rm -rf /usr/share/doc/*",
      "sudo rm -rf /usr/share/man/*",
      "sudo rm -rf /var/cache/debconf/*",
      "sudo rm -rf /home/cirun/.cache/*",
      "sudo rm -rf /root/.cache/*",
      "sudo find /var/log -type f -exec truncate -s 0 {} \\;",
      "sudo rm -rf /var/log/journal/*",
      "echo 'Image preparation completed'",
      "echo 'Build completed at $(date)' > /tmp/build-info",
      "echo 'CI trigger update'"
    ]
  }

  # Final validation
  provisioner "shell" {
    inline = [
      "echo 'Validating installation...'",
      "docker --version",
      "docker compose version",
      "echo 'Docker installed successfully'"
    ]
  }

  post-processor "manifest" {
    output     = "manifest.json"
    strip_path = true
    custom_data = {
      image_name = "ubuntu-base"
      image_tag  = var.image_tag
      build_time = timestamp()
      vm_name    = "{{ .MedaVMName }}"
      vm_ip      = "{{ .MedaVMIP }}"
    }
  }
}
