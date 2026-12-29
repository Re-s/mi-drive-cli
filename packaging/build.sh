#!/bin/sh
set -eu
cd "$(dirname "$0")/.."
root=$(mktemp -d)
trap 'rm -rf "$root"' EXIT
mkdir -p "$root/DEBIAN" "$root/usr/bin" "$root/usr/share/applications" "$root/usr/share/mi-drive"
cat > "$root/DEBIAN/control" <<'EOF'
Package: mi-drive-linux
Version: 1.2.0-1
Architecture: all
Maintainer: Mi Drive Linux <maintainer@example.invalid>
Depends: python3 (>= 3.10), python3-gi, gir1.2-gtk-4.0 (>= 4.8), python3-requests
Description: Unofficial GTK desktop client for Xiaomi Cloud Drive
EOF
cp -R mi_drive "$root/usr/share/mi-drive/"
find "$root/usr/share/mi-drive" -name __pycache__ -type d -prune -exec rm -r {} +
cp packaging/mi-drive.desktop "$root/usr/share/applications/"
cat > "$root/usr/bin/mi-drive" <<'EOF'
#!/bin/sh
cd /usr/share/mi-drive || exit 1
exec /usr/bin/python3 -m mi_drive "$@"
EOF
chmod 755 "$root" "$root/usr/bin/mi-drive"
dpkg-deb --build --root-owner-group "$root" mi-drive-linux_1.2.0-1_all.deb
