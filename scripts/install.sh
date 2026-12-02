#!/bin/sh
# Install ael for this user: scripts/install.sh [PREFIX] [ael binary | client .tar.gz]
# After the first install, use `ael upgrade` instead.
set -eu
prefix=${1:-"$HOME/.local"}
source=${2:-"dist/bin/ael-$(uname -s | tr A-Z a-z)-$(uname -m | sed 's/x86_64/amd64/;s/aarch64/arm64/')"}
mkdir -p "$prefix/bin"
case "$source" in
  *.tar.gz)
    stage=$(mktemp -d "$prefix/bin/.ael-install.XXXXXX")
    trap 'rm -rf "$stage"' EXIT
    tar -xzf "$source" -C "$stage" ael
    install -m 0755 "$stage/ael" "$prefix/bin/ael" ;;
  *)
    [ -x "$source" ] || { echo "no executable at $source; build with scripts/package.sh or pass a client package" >&2; exit 1; }
    install -m 0755 "$source" "$prefix/bin/ael" ;;
esac
"$prefix/bin/ael" version
case ":$PATH:" in *":$prefix/bin:"*) ;; *) echo "add $prefix/bin to PATH" ;; esac
