#!/bin/sh
set -eu
umask 022
cd "$(dirname "$0")/.."
export CGO_ENABLED=0
arch=${ARCH:-amd64}
case "$arch" in amd64|arm64) ;; *) echo 'ARCH must be amd64 or arm64' >&2; exit 2;; esac
version=${VERSION:-2.3.0~dev11}
go mod verify
hostos=$(go env GOHOSTOS)
hostarch=$(go env GOHOSTARCH)
(cd third_party/xiaomi-drive-go && GOOS="$hostos" GOARCH="$hostarch" go test ./...)
GOOS="$hostos" GOARCH="$hostarch" go test ./...
GOOS="$hostos" GOARCH="$hostarch" go test github.com/chzyer/readline
binary="bin/mi-drive-cli-linux-$arch"
GOOS=linux GOARCH="$arch" go build -trimpath -ldflags='-s -w' -o "$binary" ./cmd/mi-drive-cli
if [ "$hostos" = linux ] && [ "$arch" = "$hostarch" ]; then cp "$binary" bin/mi-drive-cli; fi
root=$(mktemp -d)
chmod 755 "$root"
trap 'rm -rf "$root"' EXIT
mkdir -p "$root/DEBIAN" "$root/usr/bin" "$root/usr/share/doc/mi-drive-cli"
install -m755 "$binary" "$root/usr/bin/mi-drive-cli"
cat > "$root/DEBIAN/control" <<EOF
Package: mi-drive-cli
Version: $version
Architecture: $arch
Maintainer: Mi Drive Linux contributors <noreply@localhost>
Depends: ca-certificates
Suggests: xdg-utils, fuse3
Description: Unofficial standalone Xiaomi Drive command-line client
EOF
for mod in github.com/Guyuepp/xiaomi-drive-go github.com/spf13/pflag rsc.io/qr github.com/chzyer/readline golang.org/x/sys github.com/hanwen/go-fuse/v2; do
    echo "$mod"
    cat "$(go list -m -f '{{.Dir}}' "$mod")/LICENSE"
done > "$root/usr/share/doc/mi-drive-cli/copyright"
dpkg-deb --root-owner-group --build "$root" "mi-drive-cli_${version}_${arch}.deb"
