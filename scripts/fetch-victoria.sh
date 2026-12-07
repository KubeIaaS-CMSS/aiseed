#!/usr/bin/env bash
# fetch-victoria.sh — put the bundled VictoriaMetrics / VictoriaLogs binaries
# in victoria/ (ADR 0087). The names, checksums and upstream archives all come
# from victoria/manifest.txt; nothing here knows a version.
#
# Usage:
#   scripts/fetch-victoria.sh              # this host's arch, skipping what is already there
#   scripts/fetch-victoria.sh --all        # every platform in the manifest (release packaging)
#   scripts/fetch-victoria.sh --check      # verify only, download nothing (packaging gate)
#   scripts/fetch-victoria.sh --into DIR   # fetch this host's binaries and install them,
#                                          # renamed without the arch suffix, into DIR
#
# VICTORIA_MIRROR redirects the downloads: a directory holding the release
# archives by their upstream file name, or an http(s) base URL serving them.
# Same manifest, same checksums — a mirror is a faster path to the same bytes,
# never a different source of truth.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
manifest="$root/victoria/manifest.txt"

mode="fetch"
into=""
while [ "$#" -gt 0 ]; do
  case "$1" in
    --all) mode="all" ;;
    --check) mode="check" ;;
    --into)
      into="${2:-}"
      if [ -z "$into" ]; then
        echo "fetch-victoria: --into requires a directory" >&2
        exit 2
      fi
      shift ;;
    -h|--help) sed -n '2,16p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'; exit 0 ;;
    *) echo "fetch-victoria: unknown argument $1" >&2; exit 2 ;;
  esac
  shift
done

[ -f "$manifest" ] || { echo "fetch-victoria: $manifest is missing" >&2; exit 1; }

# arch is what the artifact names end with. A cross build asks for another
# platform through AISEED_VICTORIA_ARCH rather than guessing from the shell.
arch="${AISEED_VICTORIA_ARCH:-}"
if [ -z "$arch" ]; then
  if command -v go >/dev/null 2>&1; then
    arch="$(go env GOARCH)"
  else
    case "$(uname -m)" in
      x86_64) arch=amd64 ;;
      aarch64|arm64) arch=arm64 ;;
      *) arch="$(uname -m)" ;;
    esac
  fi
fi

sha_of() { sha256sum "$1" | cut -d' ' -f1; }

# archive_for puts the release archive in $tmp, from the mirror when one is
# configured and from upstream otherwise.
archive_for() { # url -> prints the local archive path
  local url="$1" base name
  base="$(basename "$url")"
  name="$tmp/$base"
  if [ -n "${VICTORIA_MIRROR:-}" ]; then
    local mirror="${VICTORIA_MIRROR%/}"
    case "$mirror" in
      http://*|https://*)
        curl -fsSL --retry 3 --connect-timeout 20 -o "$name" "$mirror/$base" ;;
      *)
        [ -f "$mirror/$base" ] || {
          echo "fetch-victoria: $mirror/$base is missing — the mirror must hold the release archives by their upstream name" >&2
          return 1
        }
        cp "$mirror/$base" "$name" ;;
    esac
  else
    curl -fsSL --retry 3 --connect-timeout 20 -o "$name" "$url"
  fi
  printf '%s\n' "$name"
}

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

fetched=0 skipped=0
while read -r kind file sum url member; do
  case "$kind" in ''|'#'*) continue ;; esac
  target="$root/victoria/$kind/$file"

  # A host fetch takes the binaries whose name ends with this arch; --all and
  # --check look at every line, because a release ships all of them and a
  # missing platform there is a packaging bug, not a local convenience.
  if [ "$mode" = "fetch" ] && [ "${file##*-}" != "$arch" ]; then
    continue
  fi

  if [ -f "$target" ] && [ "$(sha_of "$target")" = "$sum" ]; then
    skipped=$((skipped + 1))
    continue
  fi
  if [ "$mode" = "check" ]; then
    echo "fetch-victoria: victoria/$kind/$file is missing or does not match the manifest" >&2
    exit 1
  fi

  echo "fetch-victoria: fetching victoria/$kind/$file" >&2
  archive="$(archive_for "$url")" || exit 1
  got="$(tar -xzOf "$archive" "$member" | sha256sum | cut -d' ' -f1)"
  if [ "$got" != "$sum" ]; then
    echo "fetch-victoria: $url:$member has sha256 $got, the manifest pins $sum" >&2
    echo "fetch-victoria: refusing to install it — update victoria/manifest.txt only after checking the release" >&2
    exit 1
  fi
  mkdir -p "$root/victoria/$kind"
  # Write beside the target and rename: a running server keeps executing the
  # old inode instead of failing with ETXTBSY.
  tar -xzOf "$archive" "$member" > "$target.tmp.$$"
  chmod 0755 "$target.tmp.$$"
  mv -f "$target.tmp.$$" "$target"
  fetched=$((fetched + 1))
done < "$manifest"

if [ "$mode" = "check" ]; then
  echo "fetch-victoria: every manifest artifact is present and matches" >&2
else
  echo "fetch-victoria: $fetched fetched, $skipped already in place" >&2
fi

# --into installs this host's binaries into a runtime directory under stable
# names (no arch suffix), matching what the server looks up in
# DataDir/victoria-bin. Idempotent; temp+rename keeps a running ELF safe.
if [ -n "$into" ]; then
  if [ "$mode" != "fetch" ]; then
    echo "fetch-victoria: --into only applies to the default fetch mode" >&2
    exit 2
  fi
  mkdir -p "$into"
  install_one() { # src-under-victoria dst-name
    local src="$root/victoria/$1" dst="$into/$2"
    if [ ! -f "$src" ]; then
      echo "fetch-victoria: $src is missing for arch $arch — no bundled binary for this platform" >&2
      exit 1
    fi
    cp "$src" "$dst.tmp.$$"
    chmod 0755 "$dst.tmp.$$"
    mv -f "$dst.tmp.$$" "$dst"
  }
  install_one "vm/victoria-metrics-prod-$arch" "victoria-metrics"
  install_one "vl/victoria-logs-prod-$arch" "victoria-logs"
  if [ -f "$root/victoria/LICENSE" ]; then
    cp "$root/victoria/LICENSE" "$into/VICTORIA-LICENSE"
  fi
  echo "fetch-victoria: installed binaries into $into" >&2
fi
