#!/bin/bash
# Test, then build maison for x86_64 and aarch64 into dist/: the plain binaries,
# an Arch Linux package for each, and their checksums. Needs Go, and makepkg for
# the packages.
#
# Usage: scripts/build.sh
set -euo pipefail

cd "$(dirname "$0")/.."
root=$PWD
version=$(sed -n -E 's/^const Version = "(.*)"$/\1/p' internal/maison/version.go)
[[ -n $version ]] || { echo "build: no version in version.go" >&2; exit 1; }

go vet ./...
go test -count=1 ./...

rm -rf dist
mkdir dist
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

build() {
  local goarch=$1 carch=$2
  # Static, so one binary runs on any release of the system.
  CGO_ENABLED=0 GOOS=linux GOARCH=$goarch go build -trimpath -ldflags "-s -w" -o "dist/maison-linux-$carch" ./cmd/maison

  mkdir -p "$work/$carch"
  cp packaging/PKGBUILD "$work/$carch/"
  cat >"$work/$carch/makepkg.conf" <<CONF
source /etc/makepkg.conf
CARCH=$carch
CHOST=$carch-unknown-linux-gnu
PKGEXT=.pkg.tar.zst
PKGDEST=$root/dist
PACKAGER="iwonderdesigns"
# makepkg would publish the name of every package installed on this computer.
run_pacman() { :; }
CONF
  # Each in a folder of its own, so both can run at once. Dependencies are for the machine that installs it, not this one.
  (cd "$work/$carch" && env -u PKGDEST -u PKGEXT -u PACKAGER -u CARCH MAISON_VERSION=$version MAISON_ROOT=$root \
    makepkg --config "$work/$carch/makepkg.conf" --nodeps --force >"$work/$carch/log" 2>&1) ||
    { cat "$work/$carch/log" >&2; return 1; }
}

build amd64 x86_64 & x86=$!
build arm64 aarch64 & arm=$!
wait $x86
wait $arm

for package in dist/*.pkg.tar.zst; do
  if bsdtar -xOf "$package" .BUILDINFO | grep -q '^installed'; then
    echo "build: $package lists this computer's packages" >&2
    exit 1
  fi
done

(cd dist && sha256sum maison-linux-* ./*.pkg.tar.zst | sed 's|\./||' >sha256sums.txt)
echo "Built maison $version:"
ls -lh dist | awk 'NR > 1 { print "  " $9 " (" $5 ")" }'
