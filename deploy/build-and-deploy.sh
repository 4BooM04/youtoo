#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
ROUTER_HOST="${ROUTER_HOST:-root@192.168.8.1}"

echo "Building static linux/arm64 binary..."
cd "$REPO_ROOT/router"
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -ldflags="-s -w" -o /tmp/youtoo-linux-arm64 ./cmd/youtoo

echo "Uploading binary and setup script to $ROUTER_HOST..."
scp -O /tmp/youtoo-linux-arm64 "$ROUTER_HOST:/tmp/youtoo"
scp -O "$SCRIPT_DIR/setup-router.sh" "$ROUTER_HOST:/tmp/setup-youtoo.sh"

echo "Installing binary and starting service on $ROUTER_HOST..."
ssh "$ROUTER_HOST" "RUN_SETUP=${RUN_SETUP:-0} sh -s" << 'REMOTE'
  set -eu
  mkdir -p /usr/local/bin
  mv /tmp/youtoo /usr/local/bin/youtoo
  chmod 755 /usr/local/bin/youtoo
  if [ "$RUN_SETUP" = "1" ]; then
    sh /tmp/setup-youtoo.sh
  fi
  rm -f /tmp/setup-youtoo.sh
  /etc/init.d/youtoo restart
  sleep 1
  /usr/local/bin/youtoo check-vpn --require-all
REMOTE

echo "Done! Web UI available at http://192.168.8.1:9093"
