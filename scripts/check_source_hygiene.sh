#!/bin/sh
set -eu

# macOS Finder/AppleDouble sidecars are never source files. When a checkout is
# packed with the default macOS tar settings they can land beside Go files and
# make scanners report misleading parser errors (for example NUL in a metric
# inventory). Fail at the boundary with the offending paths and a remediation.
found=$(find . -path './.git' -prune -o -type f -name '._*' -print)
if [ -n "$found" ]; then
	printf '%s\n' 'source tree contains macOS AppleDouble files (._*):' >&2
	printf '%s\n' "$found" >&2
	printf '%s\n' 'remove them and recreate archives with COPYFILE_DISABLE=1.' >&2
	exit 1
fi
