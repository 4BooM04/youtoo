#!/usr/bin/env bash
set -euo pipefail

ROUTER_URL="${ROUTER_URL:-http://192.168.8.1:9093}"
PROBE_URL="${PROBE_URL:-https://www.youtube.com/watch?v=dQw4w9WgXcQ}"

usage() {
  cat >&2 << 'EOF'
Usage:
  ./deploy/export-cookies.sh --list
  ./deploy/export-cookies.sh <browser-spec> [<browser-spec> ...]

Examples:
  ./deploy/export-cookies.sh "chrome:Default" "chrome:Profile 1"
  ./deploy/export-cookies.sh "chrome:$HOME/Library/Application Support/Google/Chrome Canary/Default"
  ROUTER_URL=http://192.168.8.1:9093 ./deploy/export-cookies.sh "firefox:default-release"

Note (macOS):
  Reading Chrome/Edge cookie DBs from Terminal requires Full Disk Access.
  Easier zero-permission option: reload extension/ in chrome://extensions
  and click "Download cookies.txt" in each profile, then upload via http://192.168.8.1:9093.
EOF
}

list_macos_browsers() {
  local app_support="$HOME/Library/Application Support"
  local specs=(
    "Google Chrome|Google/Chrome|chrome|name"
    "Google Chrome Beta|Google/Chrome Beta|chrome|path"
    "Google Chrome Canary|Google/Chrome Canary|chrome|path"
    "Chromium|Chromium|chromium|name"
    "Brave Browser|BraveSoftware/Brave-Browser|brave|name"
    "Arc|Arc/User Data|chrome|path"
    "Vivaldi|Vivaldi|vivaldi|name"
    "Microsoft Edge|Microsoft Edge|edge|name"
    "Firefox|Firefox/Profiles|firefox|name"
  )

  echo "Detected macOS browser directories:"
  local entry label rel ytdlp_browser mode dir out prof
  for entry in "${specs[@]}"; do
    IFS='|' read -r label rel ytdlp_browser mode <<< "$entry"
    dir="$app_support/$rel"
    [ -d "$dir" ] || continue

    if ! out="$(ls -1 "$dir" 2>&1)"; then
      echo "  [BLOCKED] $label ($dir)"
      echo "            -> macOS Privacy / Full Disk Access required for Terminal"
      continue
    fi

    echo "  [OK]      $label ($dir)"
    while IFS= read -r prof; do
      [ -n "$prof" ] || continue
      if [ "$ytdlp_browser" = "firefox" ]; then
        [ -d "$dir/$prof" ] || continue
        echo "            -> spec: ${ytdlp_browser}:${prof}"
      else
        case "$prof" in
          Default|Profile\ *|Guest\ Profile)
            [ -d "$dir/$prof" ] || continue
            if [ "$mode" = "path" ]; then
              echo "            -> spec: ${ytdlp_browser}:${dir}/${prof}"
            else
              echo "            -> spec: ${ytdlp_browser}:${prof}"
            fi
            ;;
        esac
      fi
    done <<< "$out"
  done

  echo ""
  echo "Easiest option (no Full Disk Access needed): click 'Download cookies.txt' in the YouToo Chrome extension per profile and upload at $ROUTER_URL."
}

print_tcc_help() {
  local dir="$1"
  cat >&2 << EOF
Error: macOS Privacy (TCC) blocked Terminal from reading:
  $dir

Choose one option:
  Option A (easiest, zero macOS permissions):
    Reload the YouToo extension in chrome://extensions, click "Download cookies.txt"
    inside each Chrome profile, and upload them at $ROUTER_URL.

  Option B (grant Terminal Full Disk Access):
    Open System Settings -> Privacy & Security -> Full Disk Access,
    enable your terminal app, restart the terminal, and re-run this script.

  Option C (inspect readable browsers/profiles on this Mac):
    Run: ./deploy/export-cookies.sh --list
EOF
}

check_macos_access() {
  [ "$(uname -s)" = "Darwin" ] || return 0
  local spec="$1"
  local browser_part="${spec%%:*}"
  browser_part="${browser_part%%+*}"
  browser_part="$(printf '%s' "$browser_part" | tr '[:upper:]' '[:lower:]')"

  local rest=""
  if [[ "$spec" == *:* ]]; then
    rest="${spec#*:}"
    rest="${rest%%::*}"
  fi

  local check_dir=""
  if [[ "$rest" == /* ]]; then
    check_dir="$rest"
  elif [[ "$rest" == ~/* ]]; then
    check_dir="$HOME/${rest#\~/}"
  else
    local base="$HOME/Library/Application Support"
    case "$browser_part" in
      chrome)   check_dir="$base/Google/Chrome" ;;
      chromium) check_dir="$base/Chromium" ;;
      brave)    check_dir="$base/BraveSoftware/Brave-Browser" ;;
      vivaldi)  check_dir="$base/Vivaldi" ;;
      edge)     check_dir="$base/Microsoft Edge" ;;
      firefox)  check_dir="$base/Firefox/Profiles" ;;
    esac
  fi

  if [ -n "$check_dir" ] && [ -d "$check_dir" ]; then
    if ! ls -1 "$check_dir" >/dev/null 2>&1; then
      print_tcc_help "$check_dir"
      exit 1
    fi
  fi
}

filter_youtube_cookies() {
  local src="$1"
  local dst="$2"
  awk -F'\t' '
    BEGIN { count = 0 }
    /^#HttpOnly_/ || !/^#/ {
      if (NF == 7) {
        dom = tolower($1)
        sub(/^#httponly_/, "", dom)
        if (dom ~ /(^|\.)(youtube\.com|google\.com|youtu\.be|googleusercontent\.com)$/) {
          print $0
          count++
        }
        next
      }
    }
    /^#/ && !/^#HttpOnly_/ { print $0 }
    END { if (count == 0) exit 2 }
  ' "$src" > "$dst"
}

if [ "$#" -eq 1 ] && { [ "$1" = "--list" ] || [ "$1" = "-l" ]; }; then
  list_macos_browsers
  exit 0
fi

if [ "$#" -lt 1 ] || [ "$1" = "--help" ] || [ "$1" = "-h" ]; then
  usage
  exit 2
fi

if ! command -v yt-dlp >/dev/null 2>&1; then
  echo "Error: yt-dlp not found in PATH on this machine." >&2
  exit 1
fi
if ! command -v curl >/dev/null 2>&1; then
  echo "Error: curl not found in PATH." >&2
  exit 1
fi

TMP_DIR="$(mktemp -d)"
trap 'rm -rf "$TMP_DIR"' EXIT

idx=0
for spec in "$@"; do
  idx=$((idx + 1))
  check_macos_access "$spec"

  safe_name="$(printf '%s' "$spec" | tr -cs 'A-Za-z0-9._-' '_' | sed 's/^_*//;s/_*$//')"
  [ -n "$safe_name" ] || safe_name="account_${idx}"
  raw_file="$TMP_DIR/${safe_name}.raw.txt"
  cookie_file="$TMP_DIR/${safe_name}.txt"

  echo "[$idx/$#] Extracting cookies from browser spec '$spec'..."
  yt_err=""
  if ! yt_err="$(yt-dlp \
    --no-config \
    --cookies-from-browser "$spec" \
    --cookies "$raw_file" \
    --skip-download \
    --no-warnings \
    "$PROBE_URL" 2>&1 >/dev/null)"; then
    if [ ! -s "$raw_file" ]; then
      echo "$yt_err" >&2
      echo "Error: failed to extract non-empty cookies for '$spec'." >&2
      exit 1
    fi
  fi

  if [ ! -s "$raw_file" ]; then
    [ -n "$yt_err" ] && echo "$yt_err" >&2
    echo "Error: failed to extract non-empty cookies for '$spec'." >&2
    exit 1
  fi

  if ! filter_youtube_cookies "$raw_file" "$cookie_file"; then
    echo "Error: no YouTube/Google cookies found in profile '$spec'. Sign in to music.youtube.com first." >&2
    exit 1
  fi

  echo "[$idx/$#] Uploading ${safe_name}.txt (YouTube/Google cookies only) to $ROUTER_URL/api/cookies..."
  resp="$(curl -fsS -F "file=@${cookie_file};filename=${safe_name}.txt" "${ROUTER_URL%/}/api/cookies")"
  echo "Uploaded ${safe_name}.txt -> $resp"
done

echo "All $idx cookie file(s) uploaded to $ROUTER_URL."
