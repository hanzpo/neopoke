#!/usr/bin/env bash
# Installs the Go toolchain the daemon is built with into /usr/local/go, unless that
# version is already there. Idempotent; run by provision.sh and deploy.sh (as ubuntu).
set -euo pipefail
GO_VERSION=1.27.1
# On every user's PATH (workers change and test this repo too).
link() { sudo ln -sf /usr/local/go/bin/go /usr/local/bin/go && sudo ln -sf /usr/local/go/bin/gofmt /usr/local/bin/gofmt; }
if [ "$(/usr/local/go/bin/go env GOVERSION 2>/dev/null)" = "go$GO_VERSION" ]; then
  link
  exit 0
fi
case "$(uname -m)" in aarch64 | arm64) GOARCH=arm64 ;; *) GOARCH=amd64 ;; esac
tarball="go$GO_VERSION.linux-$GOARCH.tar.gz"
tmp=$(mktemp)
curl -fsSL "https://dl.google.com/go/$tarball" -o "$tmp"
# The published SHA-256 sits next to the tarball; refuse anything else.
want=$(curl -fsSL "https://dl.google.com/go/$tarball.sha256")
echo "$want  $tmp" | sha256sum -c --quiet - || { rm -f "$tmp"; echo "go tarball checksum mismatch" >&2; exit 1; }
sudo rm -rf /usr/local/go && sudo tar -C /usr/local -xzf "$tmp"
rm -f "$tmp"
link
echo "installed go $GO_VERSION"
