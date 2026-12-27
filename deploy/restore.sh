#!/bin/sh
# /usr/libexec/youtoo/restore.sh
# Idempotent setup and post-firmware-upgrade self-heal for youtoo on GL-MT6000 / OpenWrt.
set -eu

MODE="${1:-}"
LOCK_DIR="/var/lock/youtoo-restore.lock"
YOUTOO_GID=225
YOUTOO_GROUP="youtoo"
PY_DIR="/opt/python312"
PY_URL="https://github.com/astral-sh/python-build-standalone/releases/download/20261110/cpython-3.12.16%2B20261110-aarch64-unknown-linux-musl-install_only_stripped.tar.gz"
YTDLP_URL="https://github.com/yt-dlp/yt-dlp/releases/latest/download/yt-dlp"
YOUTOO_BIN="/usr/bin/youtoo"

log() {
  echo "[youtoo-restore $(date '+%Y-%m-%d %H:%M:%S')] $*"
}

if ! mkdir "$LOCK_DIR" 2>/dev/null; then
  log "Another restore instance is running; exiting."
  exit 0
fi
trap 'rmdir "$LOCK_DIR" 2>/dev/null || true' EXIT

wait_for_network() {
  i=0
  while [ "$i" -lt 30 ]; do
    if curl -4 -fsS --max-time 5 -o /dev/null https://github.com 2>/dev/null; then
      return 0
    fi
    i=$((i + 1))
    sleep 5
  done
  log "Warning: network not ready after 150s; continuing best-effort."
  return 1
}

ensure_sysupgrade_entries() {
  touch /etc/sysupgrade.conf
  for entry in \
    "/usr/bin/youtoo" \
    "/etc/init.d/youtoo" \
    "/usr/libexec/youtoo/" \
    "/usr/local/share/youtoo-cookies/" \
    "/etc/firewall.user" \
    "/etc/rc.local" \
    "/etc/opkg/customfeeds.conf" \
    "/etc/opkg/keys/"; do
    grep -Fxq "$entry" /etc/sysupgrade.conf || echo "$entry" >> /etc/sysupgrade.conf
  done
}

ensure_rc_local_hook() {
  [ -f /etc/rc.local ] || printf '#!/bin/sh\nexit 0\n' > /etc/rc.local
  if grep -q "# BEGIN youtoo-restore hook" /etc/rc.local; then
    return 0
  fi
  awk '
  BEGIN {
    hook = "# BEGIN youtoo-restore hook\n( sleep 60 && [ -x \"/usr/libexec/youtoo/restore.sh\" ] && sh \"/usr/libexec/youtoo/restore.sh\" --auto >>/tmp/youtoo-restore.log 2>&1 ) &\n# END youtoo-restore hook\n"
  }
  /^exit 0$/ && !done { printf "%s", hook; done=1 }
  { print }
  END { if (!done) printf "%s", hook }
  ' /etc/rc.local > /etc/rc.local.tmp
  mv /etc/rc.local.tmp /etc/rc.local
  chmod 755 /etc/rc.local
}

ensure_users_and_dirs() {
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

  mkdir -p /usr/local/bin /usr/local/lib /opt /var/run/youtoo /usr/local/share/youtoo-cache /usr/local/share/youtoo-cookies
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

  if [ -x "$YOUTOO_BIN" ] && [ ! -e /usr/local/bin/youtoo ]; then
    ln -sf "$YOUTOO_BIN" /usr/local/bin/youtoo
  fi

  if [ -d /tmp/mountd/disk1_part1 ]; then
    mkdir -p /tmp/mountd/disk1_part1/Download/music
    chown "225:$YOUTOO_GID" /tmp/mountd/disk1_part1/Download/music
    chmod 2775 /tmp/mountd/disk1_part1/Download/music
  fi
}

ensure_firewall() {
  [ -f /etc/firewall.user ] || printf '#!/bin/sh\nexit 0\n' > /etc/firewall.user

  # Strip legacy single-tunnel rules if present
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
  sh /etc/firewall.user || true
}

ensure_opkg_deps() {
  need=""
  command -v ffmpeg >/dev/null 2>&1 || need="$need ffmpeg"
  command -v ffprobe >/dev/null 2>&1 || need="$need ffprobe"
  [ -f /etc/ssl/certs/ca-certificates.crt ] || need="$need ca-certificates ca-bundle"
  if [ -n "$need" ]; then
    log "Installing missing opkg dependencies:$need"
    opkg update || true
    # shellcheck disable=SC2086
    opkg install $need || true
  fi
}

ensure_python_and_ytdlp() {
  if [ ! -x "$PY_DIR/bin/python3" ]; then
    log "Installing Python 3.12 (musl arm64)..."
    curl -fL --max-time 120 "$PY_URL" -o /tmp/python312.tar.gz
    rm -rf "$PY_DIR" /opt/python
    tar -xzf /tmp/python312.tar.gz -C /opt
    mv /opt/python "$PY_DIR"
    rm -f /tmp/python312.tar.gz
  fi

  if ! "$PY_DIR/bin/python3" -c "import mutagen" 2>/dev/null; then
    log "Installing mutagen..."
    SSL_CERT_FILE=/etc/ssl/certs/ca-certificates.crt "$PY_DIR/bin/python3" - << 'PYEOF'
import json, os, urllib.request, zipfile
data = json.loads(urllib.request.urlopen("https://pypi.org/pypi/mutagen/json", timeout=30).read())
whl = next(u for u in data["urls"] if u["packagetype"] == "bdist_wheel" and u["filename"].endswith("py3-none-any.whl"))
urllib.request.urlretrieve(whl["url"], "/tmp/mutagen.whl")
with zipfile.ZipFile("/tmp/mutagen.whl") as z:
    z.extractall("/opt/python312/lib/python3.12/site-packages")
os.remove("/tmp/mutagen.whl")
PYEOF
    chmod -R a+rX "$PY_DIR/lib/python3.12/site-packages"/mutagen*
  fi

  if [ ! -s /usr/local/lib/yt-dlp.zipapp ] || [ ! -x /usr/local/bin/yt-dlp ]; then
    log "Installing yt-dlp zipapp..."
    curl -fL --max-time 60 "$YTDLP_URL" -o /usr/local/lib/yt-dlp.zipapp.tmp
    chmod 644 /usr/local/lib/yt-dlp.zipapp.tmp
    mv /usr/local/lib/yt-dlp.zipapp.tmp /usr/local/lib/yt-dlp.zipapp
    cat << 'EOF' > /usr/local/bin/yt-dlp
#!/bin/sh
export SSL_CERT_FILE=/etc/ssl/certs/ca-certificates.crt
exec /opt/python312/bin/python3 /usr/local/lib/yt-dlp.zipapp "$@"
EOF
    chmod 755 /usr/local/bin/yt-dlp
  fi
}

ensure_service() {
  if [ -x /etc/init.d/youtoo ]; then
    /etc/init.d/youtoo enable || true
    if [ "$MODE" = "--postinst" ] || ! pgrep -f "/usr/bin/youtoo serve" >/dev/null 2>&1; then
      /etc/init.d/youtoo restart || true
    fi
  fi
}

log "Starting restore (mode=${MODE:-manual})..."
ensure_sysupgrade_entries
ensure_rc_local_hook
ensure_users_and_dirs
ensure_firewall

if [ "$MODE" = "--auto" ]; then
  # Fast path: if everything is already present and service is running, exit immediately.
  if command -v ffmpeg >/dev/null 2>&1 \
    && command -v ffprobe >/dev/null 2>&1 \
    && [ -x "$PY_DIR/bin/python3" ] \
    && "$PY_DIR/bin/python3" -c "import mutagen" 2>/dev/null \
    && [ -x /usr/local/bin/yt-dlp ] \
    && pgrep -f "/usr/bin/youtoo serve" >/dev/null 2>&1; then
    log "All dependencies and service healthy; nothing to restore."
    exit 0
  fi
  wait_for_network || true
  ensure_opkg_deps
elif [ "$MODE" != "--postinst" ]; then
  ensure_opkg_deps
fi

ensure_python_and_ytdlp || log "Warning: python/yt-dlp install failed; will retry on next boot."
ensure_service
log "Restore complete."
