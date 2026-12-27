#!/bin/sh
set -eu

YOUTOO_GID=225
YOUTOO_GROUP="youtoo"
BIN_DIR="/usr/local/bin"
LIB_DIR="/usr/local/lib"
PY_DIR="/opt/python312"
PY_URL="https://github.com/astral-sh/python-build-standalone/releases/download/20261110/cpython-3.12.16%2B20261110-aarch64-unknown-linux-musl-install_only_stripped.tar.gz"
YTDLP_URL="https://github.com/yt-dlp/yt-dlp/releases/latest/download/yt-dlp"

echo "[1/5] Installing OpenWrt dependencies (ffmpeg, ffprobe, ca-certificates, ca-bundle)..."
opkg update
opkg install ffmpeg ffprobe ca-certificates ca-bundle

echo "[2/5] Installing Python 3.12 (musl arm64) and yt-dlp zipapp..."
mkdir -p "$BIN_DIR" "$LIB_DIR" /opt
rm -rf /opt/node20 /opt/node22 "$BIN_DIR/qjs" "$BIN_DIR/qjs-locked" "$BIN_DIR/bun"
if [ ! -x "$PY_DIR/bin/python3" ]; then
  curl -fL "$PY_URL" -o /tmp/python312.tar.gz
  rm -rf "$PY_DIR" /opt/python
  tar -xzf /tmp/python312.tar.gz -C /opt
  mv /opt/python "$PY_DIR"
  rm -f /tmp/python312.tar.gz
fi
if ! "$PY_DIR/bin/python3" -c "import mutagen" 2>/dev/null; then
  SSL_CERT_FILE=/etc/ssl/certs/ca-certificates.crt "$PY_DIR/bin/python3" - << 'PYEOF'
import json, os, urllib.request, zipfile
data = json.loads(urllib.request.urlopen("https://pypi.org/pypi/mutagen/json").read())
whl = next(u for u in data["urls"] if u["packagetype"] == "bdist_wheel" and u["filename"].endswith("py3-none-any.whl"))
urllib.request.urlretrieve(whl["url"], "/tmp/mutagen.whl")
with zipfile.ZipFile("/tmp/mutagen.whl") as z:
    z.extractall("/opt/python312/lib/python3.12/site-packages")
os.remove("/tmp/mutagen.whl")
PYEOF
  chmod -R a+rX "$PY_DIR/lib/python3.12/site-packages"/mutagen*
fi
curl -fL "$YTDLP_URL" -o "$LIB_DIR/yt-dlp.zipapp.tmp"
chmod 644 "$LIB_DIR/yt-dlp.zipapp.tmp"
mv "$LIB_DIR/yt-dlp.zipapp.tmp" "$LIB_DIR/yt-dlp.zipapp"
cat << 'EOF' > "$BIN_DIR/yt-dlp"
#!/bin/sh
export SSL_CERT_FILE=/etc/ssl/certs/ca-certificates.crt
exec /opt/python312/bin/python3 /usr/local/lib/yt-dlp.zipapp "$@"
EOF
chmod 755 "$BIN_DIR/yt-dlp"
"$BIN_DIR/yt-dlp" --version

echo "[3/5] Ensuring group $YOUTOO_GROUP (gid=$YOUTOO_GID), users youtoo..youtoo4 (uid=225..228), and directories..."
if ! grep -q "^${YOUTOO_GROUP}:" /etc/group; then
  echo "${YOUTOO_GROUP}:x:${YOUTOO_GID}:root" >> /etc/group
fi

ensure_user() {
  uname="$1"
  uid="$2"
  if grep -q "^${uname}:" /etc/passwd; then
    sed -i "s|^${uname}:x:${uid}:[0-9]*:|${uname}:x:${uid}:${YOUTOO_GID}:|" /etc/passwd
  else
    echo "${uname}:x:${uid}:${YOUTOO_GID}:${uname}:/var/run/youtoo:/bin/false" >> /etc/passwd
  fi
}

ensure_user "youtoo"  225
ensure_user "youtoo2" 226
ensure_user "youtoo3" 227
ensure_user "youtoo4" 228

mkdir -p /var/run/youtoo /usr/local/share/youtoo-cache /usr/local/share/youtoo-cookies
chown root:"$YOUTOO_GID" /var/run/youtoo /usr/local/share/youtoo-cache /usr/local/share/youtoo-cookies
chmod 755 /var/run/youtoo
chmod 775 /usr/local/share/youtoo-cache
chmod 750 /usr/local/share/youtoo-cookies

for i in 1 2 3 4; do
  uid=$((224 + i))
  mkdir -p "/var/run/youtoo/wgclient${i}" "/usr/local/share/youtoo-cache/wgclient${i}"
  chown "$uid:$YOUTOO_GID" "/var/run/youtoo/wgclient${i}" "/usr/local/share/youtoo-cache/wgclient${i}"
  chmod 750 "/var/run/youtoo/wgclient${i}" "/usr/local/share/youtoo-cache/wgclient${i}"
done

if [ -d /tmp/mountd/disk1_part1 ]; then
  mkdir -p /tmp/mountd/disk1_part1/Download/music
  chown "225:$YOUTOO_GID" /tmp/mountd/disk1_part1/Download/music
  chmod 2775 /tmp/mountd/disk1_part1/Download/music
fi

echo "[4/5] Configuring wgclient1-4 killswitches, routes & DNS redirection in /etc/firewall.user..."
# Remove legacy single-tunnel live iptables rules so gid 2100 never blocks wgclient2-4
iptables -t nat -D OUTPUT -p udp -m owner --gid-owner 2100 --dport 53 -j REDIRECT --to-ports 2153 2>/dev/null || true
iptables -t nat -D OUTPUT -p tcp -m owner --gid-owner 2100 --dport 53 -j REDIRECT --to-ports 2153 2>/dev/null || true
iptables -D OUTPUT -m owner --uid-owner 225 -j youtoo_killswitch 2>/dev/null || true
iptables -D OUTPUT -m owner --gid-owner 2100 -j youtoo_killswitch 2>/dev/null || true
iptables -F youtoo_killswitch 2>/dev/null || true
iptables -X youtoo_killswitch 2>/dev/null || true
ip6tables -D OUTPUT -m owner --uid-owner 225 -j youtoo_killswitch 2>/dev/null || true
ip6tables -D OUTPUT -m owner --gid-owner 2100 -j youtoo_killswitch 2>/dev/null || true
ip6tables -F youtoo_killswitch 2>/dev/null || true
ip6tables -X youtoo_killswitch 2>/dev/null || true

# Strip existing managed blocks (legacy WGCLIENT1 or WGCLIENT) if re-running
if grep -q "# BEGIN YOUTOO WGCLIENT" /etc/firewall.user; then
  awk '/# BEGIN YOUTOO WGCLIENT/{skip=1;next} /# END YOUTOO WGCLIENT/{skip=0;next} !skip' /etc/firewall.user > /etc/firewall.user.tmp
  mv /etc/firewall.user.tmp /etc/firewall.user
fi

awk '
BEGIN {
  block = "# BEGIN YOUTOO WGCLIENT\n" \
    "for i in 1 2 3 4; do\n" \
    "  uid=$((224 + i))\n" \
    "  tbl=$((1000 + i))\n" \
    "  dnsport=$((2053 + i * 100))\n" \
    "  pref=$((5000 + i))\n" \
    "  iface=\"wgclient${i}\"\n" \
    "  chain=\"youtoo_ks_${i}\"\n" \
    "  ip_n=$(ip -4 addr show dev \"$iface\" 2>/dev/null | awk \x27/inet /{print $2}\x27 | cut -d/ -f1)\n" \
    "  [ -n \"$ip_n\" ] && ip route replace default dev \"$iface\" proto static scope global src \"$ip_n\" table \"$tbl\" 2>/dev/null || true\n" \
    "  iptables -t nat -C OUTPUT -p udp -m owner --uid-owner \"$uid\" --dport 53 -j REDIRECT --to-ports \"$dnsport\" 2>/dev/null || iptables -t nat -I OUTPUT 1 -p udp -m owner --uid-owner \"$uid\" --dport 53 -j REDIRECT --to-ports \"$dnsport\"\n" \
    "  iptables -t nat -C OUTPUT -p tcp -m owner --uid-owner \"$uid\" --dport 53 -j REDIRECT --to-ports \"$dnsport\" 2>/dev/null || iptables -t nat -I OUTPUT 1 -p tcp -m owner --uid-owner \"$uid\" --dport 53 -j REDIRECT --to-ports \"$dnsport\"\n" \
    "  iptables -N \"$chain\" 2>/dev/null || true\n" \
    "  iptables -F \"$chain\"\n" \
    "  iptables -A \"$chain\" -p udp --dport 51820 -m mark --mark 0x8000/0xf000 -j ACCEPT\n" \
    "  iptables -A \"$chain\" -o lo -j ACCEPT\n" \
    "  iptables -A \"$chain\" -o br-lan -j ACCEPT\n" \
    "  iptables -A \"$chain\" -o \"$iface\" -j ACCEPT\n" \
    "  iptables -A \"$chain\" -j DROP\n" \
    "  iptables -C OUTPUT -m owner --uid-owner \"$uid\" -j \"$chain\" 2>/dev/null || iptables -I OUTPUT 1 -m owner --uid-owner \"$uid\" -j \"$chain\"\n" \
    "  ip6tables -N \"$chain\" 2>/dev/null || true\n" \
    "  ip6tables -F \"$chain\"\n" \
    "  ip6tables -A \"$chain\" -o lo -j ACCEPT\n" \
    "  ip6tables -A \"$chain\" -o br-lan -j ACCEPT\n" \
    "  ip6tables -A \"$chain\" -j DROP\n" \
    "  ip6tables -C OUTPUT -m owner --uid-owner \"$uid\" -j \"$chain\" 2>/dev/null || ip6tables -I OUTPUT 1 -m owner --uid-owner \"$uid\" -j \"$chain\"\n" \
    "  ip rule del pref \"$pref\" 2>/dev/null || true\n" \
    "  ip rule add uidrange \"${uid}-${uid}\" lookup \"$tbl\" pref \"$pref\"\n" \
    "done\n" \
    "# END YOUTOO WGCLIENT\n"
}
/^exit 0$/ && !done { printf "%s", block; done=1 }
{ print }
END { if (!done) printf "%s", block }
' /etc/firewall.user > /etc/firewall.user.tmp
mv /etc/firewall.user.tmp /etc/firewall.user
chmod 755 /etc/firewall.user
sh /etc/firewall.user

echo "[5/5] Installing procd service /etc/init.d/youtoo..."
cat << 'EOF' > /etc/init.d/youtoo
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
	# Soft throttle at 160 MiB, hard cap at 200 MiB (youtoo + yt-dlp + ffmpeg peaks ~85 MiB)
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
	procd_set_param command /usr/local/bin/youtoo serve \
		--listen 192.168.8.1:9093 \
		--root /tmp/mountd/disk1_part1 \
		--vpn-slots auto \
		--ytdlp /usr/local/bin/yt-dlp \
		--ffmpeg /usr/bin/ffmpeg \
		--cache-dir /usr/local/share/youtoo-cache \
		--cookies-dir /usr/local/share/youtoo-cookies
	procd_set_param env GOMEMLIMIT=48MiB
	procd_set_param respawn
	procd_set_param stdout 1
	procd_set_param stderr 1
	procd_close_instance
}
EOF
chmod 755 /etc/init.d/youtoo
/etc/init.d/youtoo enable

echo "Router setup complete."
