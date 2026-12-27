#!/bin/sh
# Registers the youtoo opkg feed and usign public key on a GL-MT6000 / OpenWrt aarch64_cortex-a53 router.
set -eu

FEED_URL="${FEED_URL:-https://raw.githubusercontent.com/4BooM04/youtoo/main/feed}"
FEED_LINE="src/gz youtoo ${FEED_URL}"

KEY_ID=$(curl -fsSL "${FEED_URL}/key-id" | tr -d ' \r\n')
if [ -z "$KEY_ID" ]; then
  echo "Error: could not fetch feed key-id from ${FEED_URL}/key-id" >&2
  exit 1
fi

mkdir -p /etc/opkg/keys
curl -fsSL "${FEED_URL}/${KEY_ID}" -o "/etc/opkg/keys/${KEY_ID}"
chmod 644 "/etc/opkg/keys/${KEY_ID}"

touch /etc/opkg/customfeeds.conf
if grep -q "^src/gz youtoo " /etc/opkg/customfeeds.conf; then
  sed -i "s|^src/gz youtoo .*|${FEED_LINE}|" /etc/opkg/customfeeds.conf
else
  echo "$FEED_LINE" >> /etc/opkg/customfeeds.conf
fi

touch /etc/sysupgrade.conf
for entry in "/etc/opkg/customfeeds.conf" "/etc/opkg/keys/"; do
  grep -Fxq "$entry" /etc/sysupgrade.conf || echo "$entry" >> /etc/sysupgrade.conf
done

opkg update
echo "Feed 'youtoo' installed. Install via GL.iNet Plug-ins UI or: opkg install youtoo"
