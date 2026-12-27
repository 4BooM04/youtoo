#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
FEED_DIR="$REPO_ROOT/feed"
VERSION="${VERSION:-1.0.0}"
ARCH="${ARCH:-aarch64_cortex-a53}"
PKG_NAME="youtoo"
IPK_NAME="${PKG_NAME}_${VERSION}_${ARCH}.ipk"
ROUTER_HOST="${ROUTER_HOST:-root@192.168.8.1}"
KEY_DIR="${YOUTOO_KEY_DIR:-$HOME/.config/youtoo}"
SEC_KEY="$KEY_DIR/usign.sec"
PUB_KEY="$KEY_DIR/usign.pub"

mkdir -p "$FEED_DIR" "$KEY_DIR"
chmod 700 "$KEY_DIR"

echo "[1/5] Building static linux/arm64 binary..."
cd "$REPO_ROOT/router"
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -ldflags="-s -w" -o /tmp/youtoo-pkg-bin ./cmd/youtoo

echo "[2/5] Staging OpenWrt .ipk payload..."
STAGE="$(mktemp -d /tmp/youtoo-ipk.XXXXXX)"
trap 'rm -rf "$STAGE" /tmp/youtoo-pkg-bin' EXIT

mkdir -p \
  "$STAGE/control" \
  "$STAGE/data/usr/bin" \
  "$STAGE/data/etc/init.d" \
  "$STAGE/data/usr/libexec/youtoo" \
  "$STAGE/data/lib/upgrade/keep.d"

cp /tmp/youtoo-pkg-bin "$STAGE/data/usr/bin/youtoo"
chmod 755 "$STAGE/data/usr/bin/youtoo"

cp "$SCRIPT_DIR/restore.sh" "$STAGE/data/usr/libexec/youtoo/restore.sh"
chmod 755 "$STAGE/data/usr/libexec/youtoo/restore.sh"

cat << 'EOF' > "$STAGE/data/etc/init.d/youtoo"
#!/bin/sh /etc/rc.common

START=96
STOP=10
USE_PROCD=1

apply_memory_limit() {
	[ -d /sys/fs/cgroup/services ] || return 0
	echo "+memory" > /sys/fs/cgroup/cgroup.subtree_control 2>/dev/null || true
	echo "+memory" > /sys/fs/cgroup/services/cgroup.subtree_control 2>/dev/null || true
	mkdir -p /sys/fs/cgroup/services/youtoo
	echo "+memory" > /sys/fs/cgroup/services/youtoo/cgroup.subtree_control 2>/dev/null || true
	echo 167772160 > /sys/fs/cgroup/services/youtoo/memory.high 2>/dev/null || true
	echo 209715200 > /sys/fs/cgroup/services/youtoo/memory.max 2>/dev/null || true
}

start_service() {
	mkdir -p /var/run/youtoo /usr/local/share/youtoo-cache /usr/local/share/youtoo-cookies
	chown root:225 /var/run/youtoo /usr/local/share/youtoo-cache /usr/local/share/youtoo-cookies
	chmod 755 /var/run/youtoo
	chmod 775 /usr/local/share/youtoo-cache
	chmod 750 /usr/local/share/youtoo-cookies
	for i in 1 2 3 4; do
		uid=$((224 + i))
		mkdir -p "/var/run/youtoo/wgclient${i}" "/usr/local/share/youtoo-cache/wgclient${i}"
		chown "${uid}:225" "/var/run/youtoo/wgclient${i}" "/usr/local/share/youtoo-cache/wgclient${i}"
		chmod 750 "/var/run/youtoo/wgclient${i}" "/usr/local/share/youtoo-cache/wgclient${i}"
	done
	apply_memory_limit
	procd_open_instance
	procd_set_param command /usr/bin/youtoo serve \
		--listen 192.168.8.1:9093 \
		--root /tmp/mountd/disk1_part1 \
		--vpn-slots auto \
		--ytdlp /usr/local/bin/yt-dlp \
		--ffmpeg /usr/bin/ffmpeg \
		--cache-dir /usr/local/share/youtoo-cache \
		--cookies-dir /usr/local/share/youtoo-cookies
	procd_set_param env GOMEMLIMIT=48MiB GOGC=50
	procd_set_param respawn 3600 5 5
	procd_set_param stdout 1
	procd_set_param stderr 1
	procd_close_instance
}

service_started() {
	[ -f /sys/fs/cgroup/services/youtoo/cgroup.procs ] || return 0
	sleep 1
	for pid in $(pgrep -f "/usr/bin/youtoo serve"); do
		echo "$pid" > /sys/fs/cgroup/services/youtoo/cgroup.procs 2>/dev/null || true
	done
}
EOF
chmod 755 "$STAGE/data/etc/init.d/youtoo"

cat << 'EOF' > "$STAGE/data/lib/upgrade/keep.d/youtoo"
/usr/bin/youtoo
/etc/init.d/youtoo
/usr/libexec/youtoo/
/usr/local/share/youtoo-cookies/
/etc/firewall.user
/etc/rc.local
/etc/opkg/customfeeds.conf
/etc/opkg/keys/
EOF
chmod 644 "$STAGE/data/lib/upgrade/keep.d/youtoo"

INSTALLED_SIZE=$(du -sk "$STAGE/data" | awk '{print $1}')

cat << EOF > "$STAGE/control/control"
Package: ${PKG_NAME}
Version: ${VERSION}
Depends: ffmpeg, ffprobe, ca-certificates, ca-bundle, curl
Section: sound
Architecture: ${ARCH}
Installed-Size: ${INSTALLED_SIZE}
Description: YouToo library sync service
EOF

cat << 'EOF' > "$STAGE/control/postinst"
#!/bin/sh
[ -n "${IPKG_INSTROOT:-}" ] && exit 0
if [ -x /usr/libexec/youtoo/restore.sh ]; then
  sh /usr/libexec/youtoo/restore.sh --postinst || true
fi
exit 0
EOF
chmod 755 "$STAGE/control/postinst"

cat << 'EOF' > "$STAGE/control/prerm"
#!/bin/sh
[ -n "${IPKG_INSTROOT:-}" ] && exit 0
if [ -x /etc/init.d/youtoo ]; then
  /etc/init.d/youtoo stop || true
  /etc/init.d/youtoo disable || true
fi
exit 0
EOF
chmod 755 "$STAGE/control/prerm"

cat << 'EOF' > "$STAGE/control/postrm"
#!/bin/sh
[ -n "${IPKG_INSTROOT:-}" ] && exit 0
rm -f /usr/local/bin/youtoo
if [ -f /etc/rc.local ] && grep -q "# BEGIN youtoo-restore hook" /etc/rc.local; then
  awk '/# BEGIN youtoo-restore hook/{skip=1;next} /# END youtoo-restore hook/{skip=0;next} !skip' /etc/rc.local > /etc/rc.local.tmp
  mv /etc/rc.local.tmp /etc/rc.local
  chmod 755 /etc/rc.local
fi
if [ -f /etc/firewall.user ] && grep -q "# BEGIN YOUTOO WGCLIENT" /etc/firewall.user; then
  awk '/# BEGIN YOUTOO WGCLIENT/{skip=1;next} /# END YOUTOO WGCLIENT/{skip=0;next} !skip' /etc/firewall.user > /etc/firewall.user.tmp
  mv /etc/firewall.user.tmp /etc/firewall.user
  chmod 755 /etc/firewall.user
fi
exit 0
EOF
chmod 755 "$STAGE/control/postrm"

printf '2.0\n' > "$STAGE/debian-binary"

echo "[3/5] Packing ${IPK_NAME}..."
COPYFILE_DISABLE=1 tar --format=ustar -czf "$STAGE/control.tar.gz" -C "$STAGE/control" .
COPYFILE_DISABLE=1 tar --format=ustar -czf "$STAGE/data.tar.gz" -C "$STAGE/data" .

rm -f "$FEED_DIR"/${PKG_NAME}_*.ipk
COPYFILE_DISABLE=1 tar --format=ustar -czf "$FEED_DIR/$IPK_NAME" -C "$STAGE" ./debian-binary ./control.tar.gz ./data.tar.gz

echo "[4/5] Generating feed index (Packages & Packages.gz)..."
IPK_SIZE=$(stat -f%z "$FEED_DIR/$IPK_NAME" 2>/dev/null || stat -c%s "$FEED_DIR/$IPK_NAME")
IPK_SHA256=$(shasum -a 256 "$FEED_DIR/$IPK_NAME" | awk '{print $1}')

cat << EOF > "$FEED_DIR/Packages"
Package: ${PKG_NAME}
Version: ${VERSION}
Depends: ffmpeg, ffprobe, ca-certificates, ca-bundle, curl
Section: sound
Architecture: ${ARCH}
Installed-Size: ${INSTALLED_SIZE}
Filename: ${IPK_NAME}
Size: ${IPK_SIZE}
SHA256sum: ${IPK_SHA256}
Description: YouToo library sync service

EOF

gzip -9 -n -c "$FEED_DIR/Packages" > "$FEED_DIR/Packages.gz"

echo "[5/5] Signing feed with usign..."
if command -v usign >/dev/null 2>&1; then
  if [ ! -f "$SEC_KEY" ]; then
    usign -G -s "$SEC_KEY" -p "$PUB_KEY" -c "youtoo opkg feed"
    chmod 600 "$SEC_KEY"
  fi
  usign -S -m "$FEED_DIR/Packages" -s "$SEC_KEY" -x "$FEED_DIR/Packages.sig"
  KEY_ID=$(usign -F -p "$PUB_KEY")
else
  # Sign via OpenWrt router's /usr/bin/usign (private key stays locally in $KEY_DIR and is shredded from /tmp on router)
  if [ ! -f "$SEC_KEY" ]; then
    ssh "$ROUTER_HOST" 'rm -f /tmp/.youtoo.sec /tmp/.youtoo.pub && usign -G -s /tmp/.youtoo.sec -p /tmp/.youtoo.pub -c "youtoo opkg feed"'
    scp -O "$ROUTER_HOST:/tmp/.youtoo.sec" "$SEC_KEY"
    scp -O "$ROUTER_HOST:/tmp/.youtoo.pub" "$PUB_KEY"
    ssh "$ROUTER_HOST" 'rm -f /tmp/.youtoo.sec /tmp/.youtoo.pub'
    chmod 600 "$SEC_KEY"
  fi
  scp -O "$SEC_KEY" "$ROUTER_HOST:/tmp/.youtoo.sec"
  scp -O "$PUB_KEY" "$ROUTER_HOST:/tmp/.youtoo.pub"
  scp -O "$FEED_DIR/Packages" "$ROUTER_HOST:/tmp/.youtoo.Packages"
  KEY_ID=$(ssh "$ROUTER_HOST" 'usign -S -m /tmp/.youtoo.Packages -s /tmp/.youtoo.sec -x /tmp/.youtoo.Packages.sig && usign -F -p /tmp/.youtoo.pub')
  scp -O "$ROUTER_HOST:/tmp/.youtoo.Packages.sig" "$FEED_DIR/Packages.sig"
  ssh "$ROUTER_HOST" 'rm -f /tmp/.youtoo.sec /tmp/.youtoo.pub /tmp/.youtoo.Packages /tmp/.youtoo.Packages.sig'
fi

cp "$PUB_KEY" "$FEED_DIR/$KEY_ID"
printf '%s\n' "$KEY_ID" > "$FEED_DIR/key-id"
chmod 644 "$FEED_DIR/$KEY_ID" "$FEED_DIR/key-id" "$FEED_DIR/Packages" "$FEED_DIR/Packages.gz" "$FEED_DIR/Packages.sig" "$FEED_DIR/$IPK_NAME"

echo "Built and signed feed in $FEED_DIR:"
echo "  Package: $IPK_NAME ($IPK_SIZE bytes)"
echo "  Key ID:  $KEY_ID"
