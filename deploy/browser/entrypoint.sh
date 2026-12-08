#!/bin/sh
set -eu

export HOME=/tmp/home
export XDG_CONFIG_HOME=/tmp/home/.config
export XDG_CACHE_HOME=/tmp/home/.cache
export DISPLAY=:99

mkdir -p "$HOME/.config" "$HOME/.cache" /tmp/.X11-unix

PROFILE_DIR="${BROWSER_PROFILE_DIR:-/profile}"
SCREEN_W="${BROWSER_WIDTH:-1280}"
SCREEN_H="${BROWSER_HEIGHT:-800}"
PROXY_URL="${BROWSER_PROXY_URL:-}"
VNC_PASS="${BROWSER_VNC_PASS:-}"
unset BROWSER_VNC_PASS

# Remove stale Chromium singleton locks from an interrupted shutdown.
rm -f "$PROFILE_DIR/SingletonLock" "$PROFILE_DIR/SingletonSocket" "$PROFILE_DIR/SingletonCookie"

Xvfb :99 -screen 0 "${SCREEN_W}x${SCREEN_H}x24" -nolisten tcp -ac &
XVFB_PID=$!

# Wait for X11 socket
i=0
while [ ! -S /tmp/.X11-unix/X99 ] && [ "$i" -lt 50 ]; do
  sleep 0.1
  i=$((i + 1))
done

openbox --config-file /etc/xdg/openbox/rc.xml &
WM_PID=$!

VNC_AUTH_ARGS="-nopw"
if [ -n "$VNC_PASS" ]; then
  printf "%s\n" "$VNC_PASS" > /tmp/vnc.pass
  chmod 600 /tmp/vnc.pass
  VNC_AUTH_ARGS="-passwdfile /tmp/vnc.pass"
  unset VNC_PASS
fi

# shellcheck disable=SC2086
x11vnc -display :99 -rfbport 5900 -listen 0.0.0.0 $VNC_AUTH_ARGS -forever -shared -noxdamage -noxrecord -noxfixes -q &
VNC_PID=$!

START_URL="about:blank"
if [ -d "$PROFILE_DIR/Default/Sessions" ] && [ -n "$(ls -A "$PROFILE_DIR/Default/Sessions" 2>/dev/null)" ]; then
  START_URL=""
fi

PROXY_ARGS=""
if [ -n "$PROXY_URL" ]; then
  PROXY_ARGS="--proxy-server=$PROXY_URL --proxy-bypass-list=<-loopback>"
fi

# shellcheck disable=SC2086
chromium \
  --no-sandbox \
  --disable-gpu \
  --disable-dev-shm-usage \
  --user-data-dir="$PROFILE_DIR" \
  --password-store=basic \
  --restore-last-session \
  --remote-debugging-port=9222 \
  --remote-allow-origins=* \
  --no-first-run \
  --no-default-browser-check \
  --disable-background-networking \
  --disable-sync \
  --disable-component-update \
  --disable-client-side-phishing-detection \
  --disable-default-apps \
  --disable-extensions \
  --disable-features=Translate,MediaRouter,OptimizationHints \
  --disable-quic \
  --force-webrtc-ip-handling-policy=disable_non_proxied_udp \
  --window-position=0,0 \
  --window-size="${SCREEN_W},${SCREEN_H}" \
  --start-maximized \
  $PROXY_ARGS \
  $START_URL &
CHROME_PID=$!

# Chromium 156 binds CDP to 127.0.0.1:9222 only; relay on the internal icc=false bridge.
socat TCP-LISTEN:9223,bind=0.0.0.0,reuseaddr,fork TCP:127.0.0.1:9222 &
SOCAT_PID=$!

cleanup() {
  # Ask Chromium to exit gracefully so SQLite Cookies and Sessions/Tabs flush cleanly.
  if kill -0 "$CHROME_PID" 2>/dev/null; then
    kill -TERM "$CHROME_PID" 2>/dev/null || true
    w=0
    while kill -0 "$CHROME_PID" 2>/dev/null && [ "$w" -lt 80 ]; do
      sleep 0.1
      w=$((w + 1))
    done
    kill -KILL "$CHROME_PID" 2>/dev/null || true
  fi
  kill "$SOCAT_PID" "$VNC_PID" "$WM_PID" "$XVFB_PID" 2>/dev/null || true
  wait "$CHROME_PID" 2>/dev/null || true
  exit 0
}

trap cleanup TERM INT

wait "$CHROME_PID"
RC=$?
kill "$SOCAT_PID" "$VNC_PID" "$WM_PID" "$XVFB_PID" 2>/dev/null || true
exit "$RC"
