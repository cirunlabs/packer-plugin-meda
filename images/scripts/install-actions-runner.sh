#!/usr/bin/env bash
# Bakes the GitHub Actions runner into the image so jobs skip the download.
# Registration stays per-job: no token, no config.sh run, no service here.
# The user and path match what cirun expects at job start.
#
# Required env: RUNNER_VERSION, RUNNER_SHA256_X64, RUNNER_SHA256_ARM64.
# Must run as root.
set -euo pipefail

: "${RUNNER_VERSION:?}" "${RUNNER_SHA256_X64:?}" "${RUNNER_SHA256_ARM64:?}"

RUNNER_USER=runnerx
RUNNER_UID=6249
RUNNER_DIR="/home/${RUNNER_USER}/actions-runner"

case "$(uname -m)" in
  x86_64)  arch=x64;   sha256="$RUNNER_SHA256_X64" ;;
  aarch64) arch=arm64; sha256="$RUNNER_SHA256_ARM64" ;;
  *) echo "unsupported architecture: $(uname -m)" >&2; exit 1 ;;
esac

if ! id "$RUNNER_USER" >/dev/null 2>&1; then
  adduser --disabled-password --shell /bin/bash --gecos "User" --uid "$RUNNER_UID" "$RUNNER_USER"
fi

tarball="actions-runner-linux-${arch}-${RUNNER_VERSION}.tar.gz"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

echo "Downloading ${tarball}..."
curl -fsSL -o "$tmp/$tarball" \
  "https://github.com/actions/runner/releases/download/v${RUNNER_VERSION}/${tarball}"
(cd "$tmp" && echo "${sha256}  ${tarball}" | sha256sum -c -)

mkdir -p "$RUNNER_DIR"
tar -xzf "$tmp/$tarball" -C "$RUNNER_DIR"
rm -f "$tmp/$tarball"

echo "Installing runner dependencies..."
DEBIAN_FRONTEND=noninteractive "$RUNNER_DIR/bin/installdependencies.sh"

chown -R "${RUNNER_USER}:${RUNNER_USER}" "$RUNNER_DIR"

echo "Verifying runner install..."
test -x "$RUNNER_DIR/config.sh" || { echo "config.sh missing or not executable" >&2; exit 1; }
test -d "$RUNNER_DIR/bin" || { echo "bin/ missing" >&2; exit 1; }
owner=$(stat -c %U "$RUNNER_DIR")
[ "$owner" = "$RUNNER_USER" ] || { echo "owner is $owner, expected $RUNNER_USER" >&2; exit 1; }
got=$(sudo -u "$RUNNER_USER" -H "$RUNNER_DIR/bin/Runner.Listener" --version)
[ "$got" = "$RUNNER_VERSION" ] || { echo "Runner.Listener reports '$got', expected '$RUNNER_VERSION'" >&2; exit 1; }
echo "Runner check passed: version ${got} at ${RUNNER_DIR}, owner ${owner}"
