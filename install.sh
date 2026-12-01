#!/bin/sh
# Install tacet from the GitHub releases.
#
#   curl -fsSL https://raw.githubusercontent.com/nema-im/tacet/main/install.sh | sh
#
# TACET_VERSION      version to install (e.g. 0.1.0), default: latest
# TACET_INSTALL_DIR  target directory, default: /usr/local/bin if writable,
#                    else ~/.local/bin
#
# The archive is checked against the release's checksums.txt before anything
# is installed.
set -eu

repo=nema-im/tacet

say() { printf 'tacet: %s\n' "$*" >&2; }
die() { say "$*"; exit 1; }

fetch() { # url dest
	if command -v curl >/dev/null 2>&1; then
		curl -fsSL --proto '=https' --tlsv1.2 -o "$2" "$1"
	elif command -v wget >/dev/null 2>&1; then
		wget -q -O "$2" "$1"
	else
		die "needs curl or wget"
	fi
}

case "$(uname -s)" in
	Linux) os=linux ;;
	Darwin) os=darwin ;;
	*) die "unsupported system $(uname -s); download a release from https://github.com/$repo/releases" ;;
esac
case "$(uname -m)" in
	x86_64 | amd64) arch=amd64 ;;
	arm64 | aarch64) arch=arm64 ;;
	*) die "unsupported architecture $(uname -m)" ;;
esac

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT INT TERM

version=${TACET_VERSION:-latest}
version=${version#v}
if [ "$version" = latest ]; then
	fetch "https://api.github.com/repos/$repo/releases/latest" "$tmp/latest.json"
	version=$(sed -n 's/.*"tag_name": *"v\{0,1\}\([^"]*\)".*/\1/p' "$tmp/latest.json" | head -n 1)
	[ -n "$version" ] || die "could not find the latest release"
fi

asset="tacet_${version}_${os}_${arch}.tar.gz"
base="https://github.com/$repo/releases/download/v$version"
say "downloading $asset"
fetch "$base/$asset" "$tmp/$asset"
fetch "$base/checksums.txt" "$tmp/checksums.txt"

want=$(awk -v f="$asset" '$2 == f { print $1 }' "$tmp/checksums.txt")
[ -n "$want" ] || die "$asset is not listed in checksums.txt"
if command -v sha256sum >/dev/null 2>&1; then
	got=$(sha256sum "$tmp/$asset" | awk '{ print $1 }')
else
	got=$(shasum -a 256 "$tmp/$asset" | awk '{ print $1 }')
fi
[ "$got" = "$want" ] || die "checksum mismatch for $asset"

tar -xzf "$tmp/$asset" -C "$tmp" tacet

dir=${TACET_INSTALL_DIR:-}
if [ -z "$dir" ]; then
	if [ -w /usr/local/bin ]; then dir=/usr/local/bin; else dir="$HOME/.local/bin"; fi
fi
mkdir -p "$dir"
# Write next to the target, then rename: a running tacet is never half-replaced.
cp "$tmp/tacet" "$dir/.tacet.new"
chmod 0755 "$dir/.tacet.new"
mv -f "$dir/.tacet.new" "$dir/tacet"

say "installed $("$dir/tacet" version) to $dir/tacet"
case ":$PATH:" in
	*":$dir:"*) ;;
	*) say "$dir is not in your PATH; add it, e.g. export PATH=\"$dir:\$PATH\"" ;;
esac
