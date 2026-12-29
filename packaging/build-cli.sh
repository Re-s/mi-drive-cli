#!/bin/sh
set -eu
umask 022
cd "$(dirname "$0")/.."
export CGO_ENABLED=0 GOOS=linux GOARCH=amd64
go mod verify
(cd third_party/xiaomi-drive-go && go test ./...)
go test ./...
go build -trimpath -ldflags='-s -w' -o bin/mi-drive-cli ./cmd/mi-drive-cli
root=$(mktemp -d)
chmod 755 "$root"
trap 'rm -rf "$root"' EXIT
mkdir -p "$root/DEBIAN" "$root/usr/bin" "$root/usr/share/doc/mi-drive-cli"
install -m755 bin/mi-drive-cli "$root/usr/bin/"
cat > "$root/DEBIAN/control" <<'EOF'
Package: mi-drive-cli
Version: 2.1.3-1
Architecture: amd64
Maintainer: Mi Drive Linux contributors <noreply@localhost>
Depends: ca-certificates
Suggests: xdg-utils
Description: Unofficial standalone Xiaomi Drive command-line client
EOF
for mod in github.com/Guyuepp/xiaomi-drive-go github.com/spf13/pflag rsc.io/qr; do
    echo "$mod"
    cat "$(go list -m -f '{{.Dir}}' "$mod")/LICENSE"
done > "$root/usr/share/doc/mi-drive-cli/copyright"
dpkg-deb --root-owner-group --build "$root" mi-drive-cli_2.1.3-1_amd64.deb
