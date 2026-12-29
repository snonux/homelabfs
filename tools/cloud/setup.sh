#!/bin/bash
# setup.sh: prepare a fresh Linux machine or container (Debian, Ubuntu or Fedora) for work
# on HomelabFS. Safe to call again. It needs root or sudo for the packages only.
#
# What it installs is what the tests look for: a missing tool makes a test skip,
# and a skipped test looks green. The last lines say what this machine cannot do.
set -euo pipefail
readonly LINT=v2.16.0 LEAKS=v8.30.1

as_root() { if [ "$(id -u)" = 0 ]; then "$@"; else sudo "$@"; fi; }

packages() {
	if command -v apt-get >/dev/null; then
		as_root apt-get update -q
		as_root env DEBIAN_FRONTEND=noninteractive apt-get install -y -q --no-install-recommends \
			ca-certificates git gcc libc6-dev libssl-dev make python3 shellcheck strace dash tmux rsync jq curl xz-utils \
			nfs-common nftables iproute2 util-linux procps psmisc socat fuse3 openssh-client \
			qemu-system-x86 qemu-utils genisoimage prometheus golang-go
	else
		as_root dnf -y install git gcc glibc-static openssl-devel make python3 ShellCheck strace dash tmux \
			rsync jq curl xz nfs-utils nftables iproute util-linux procps-ng psmisc socat fuse3 openssh-clients \
			qemu-system-x86-core qemu-img genisoimage golang-github-prometheus golang
	fi
}

go_tools() {
	# go.mod names the oldest Go that will do; an older one from the packages fetches it by itself.
	export GOTOOLCHAIN=auto
	go version
	# A machine can bring an older one, which the quick set refuses. It must not come first in PATH.
	PATH="$(go env GOPATH)/bin:$PATH"
	[ "v$(golangci-lint version --short 2>/dev/null)" = "$LINT" ] ||
		go install "github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$LINT"
	command -v gitleaks >/dev/null || go install "github.com/zricethezav/gitleaks/v8@$LEAKS"
	go mod download
}

report() {
	echo "== this machine: $(nproc) CPUs, $(free -g | awk '/^Mem/ {print $2}') GiB, $(df -h --output=avail . | tail -1 | tr -d ' ') free here"
	if [ -r /dev/kvm ] && [ -w /dev/kvm ]; then
		echo "KVM: yes, VMs run at full speed"
	else
		echo "KVM: NO. VMs are emulated, ten times slower or worse; timing results do not count"
	fi
	if unshare -rm true 2>/dev/null; then echo "user namespaces: yes"; else
		echo "user namespaces: NO. nsmount.sh cannot run the tests that mount; say so in every result"
	fi
	if [ -e /dev/fuse ]; then echo "FUSE: yes"; else echo "FUSE: no, its tests skip"; fi
	local t
	for t in shellcheck strace qemu-system-x86_64 genisoimage golangci-lint gitleaks; do
		command -v "$t" >/dev/null || echo "MISSING $t"
	done
}

cd "$(dirname "$0")/../.."
packages
bin=$(go env GOPATH)/bin
export PATH=$bin:$PATH
go_tools
report
echo "Put this first in PATH: $bin"
