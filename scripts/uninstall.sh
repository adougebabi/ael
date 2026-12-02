#!/bin/sh
# Remove the ael executable. Project files and server data are not touched.
set -eu
prefix=${1:-"$HOME/.local"}
rm -f "$prefix/bin/ael" "$prefix/bin/ael.previous"
echo "removed $prefix/bin/ael; project .ael/ directories and server data are unchanged"
