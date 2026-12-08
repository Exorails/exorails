#!/bin/sh
# Exorails Connect installer — Linux (amd64 / arm64) with systemd.
#
#   curl -fsSL https://api.exorails.net/connect/install.sh | sudo sh
#   curl -fsSL https://api.exorails.net/connect/install.sh | sudo sh -s -- --token <enroll token> [--name <machine name>]
#
# Installs /usr/local/bin/exorails-connect (checksum verified), a system
# user `exorails`, the systemd unit, and — when --token is given — enrolls
# the machine and starts the service. Re-running upgrades the binary.
set -eu

BASE="${EXORAILS_CONNECT_BASE:-https://api.exorails.net/connect/dist}"
API="${EXORAILS_API_URL:-https://api.exorails.net}"
BIN=/usr/local/bin/exorails-connect
UNIT=/etc/systemd/system/exorails-connect.service
CONF_DIR=/etc/exorails
SVC_USER=exorails
TOKEN=""
NAME=""
ALLOW_LOOPBACK=""
AUTO_UPDATE=1

# The same wordmark the agent prints, in the two colours the product uses.
# Silent when stdout is not a terminal or NO_COLOR is set.
if [ -t 1 ] && [ -z "${NO_COLOR:-}" ] && [ "${TERM:-}" != "dumb" ]; then
  DIM=$(printf '\033[2m'); ACCENT=$(printf '\033[1;38;5;33m'); OFF=$(printf '\033[0m')
else
  DIM=""; ACCENT=""; OFF=""
fi
RULE="──────────────────────────────────"
banner() {
  printf '\n %s%s%s\n  %sE X O R A I L S%s%s  ·  connect%s\n %s%s%s\n\n' \
    "$DIM" "$RULE" "$OFF" "$ACCENT" "$OFF" "$DIM" "$OFF" "$DIM" "$RULE" "$OFF"
}
step() { printf '  %s→%s %s\n' "$ACCENT" "$OFF" "$1"; }
banner

usage() {
  cat <<EOF
Usage: install.sh [--token <enroll token>] [--name <machine name>] [--api <url>] [--allow-loopback] [--no-auto-update]

The agent updates itself (exorails-connect-update.timer, hourly) unless
--no-auto-update is given; update by hand with: sudo exorails-connect update
EOF
}

while [ $# -gt 0 ]; do
  case "$1" in
    --token) TOKEN="$2"; shift 2 ;;
    --token=*) TOKEN="${1#--token=}"; shift ;;
    --name) NAME="$2"; shift 2 ;;
    --name=*) NAME="${1#--name=}"; shift ;;
    --api) API="$2"; shift 2 ;;
    --api=*) API="${1#--api=}"; shift ;;
    --allow-loopback) ALLOW_LOOPBACK="--allow-loopback"; shift ;;
    --no-auto-update) AUTO_UPDATE=""; shift ;;
    -h|--help) usage; exit 0 ;;
    *) echo "unknown option: $1" >&2; usage >&2; exit 2 ;;
  esac
done

# The retry line is printed in full, with every option that was given: a
# message with an ellipsis in it cannot be copied back into the shell. The
# token was not used: it still works.
if [ "$(id -u)" -ne 0 ]; then
  RETRY="${TOKEN:+ --token $TOKEN}${NAME:+ --name $NAME}"
  [ "$API" = "https://api.exorails.net" ] || RETRY="$RETRY --api $API"
  [ -z "$ALLOW_LOOPBACK" ] || RETRY="$RETRY --allow-loopback"
  [ -n "$AUTO_UPDATE" ] || RETRY="$RETRY --no-auto-update"
  printf 'This installer writes to /usr/local/bin and /etc, so it needs root. Run:\n\n  curl -fsSL %s/connect/install.sh | sudo sh%s\n\n' \
    "$API" "${RETRY:+ -s --$RETRY}" >&2
  exit 1
fi
[ "$(uname -s)" = "Linux" ] || { echo "Exorails Connect supports Linux for now (macOS is coming)." >&2; exit 1; }
command -v systemctl >/dev/null 2>&1 || { echo "systemd is required." >&2; exit 1; }

case "$(uname -m)" in
  x86_64|amd64) ARCH=amd64 ;;
  aarch64|arm64) ARCH=arm64 ;;
  *) echo "unsupported architecture: $(uname -m)" >&2; exit 1 ;;
esac

fetch() { # url dest
  if command -v curl >/dev/null 2>&1; then curl -fsSL "$1" -o "$2"
  elif command -v wget >/dev/null 2>&1; then wget -qO "$2" "$1"
  else echo "curl or wget is required" >&2; exit 1; fi
}

TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT

step "downloading exorails-connect ($ARCH)"
fetch "$BASE/exorails-connect-linux-$ARCH" "$TMP/exorails-connect"
fetch "$BASE/exorails-connect-linux-$ARCH.sha256" "$TMP/exorails-connect.sha256"
EXPECTED="$(awk '{print $1}' "$TMP/exorails-connect.sha256")"
ACTUAL="$(sha256sum "$TMP/exorails-connect" | awk '{print $1}')"
[ -n "$EXPECTED" ] && [ "$EXPECTED" = "$ACTUAL" ] || { echo "checksum mismatch, aborting" >&2; exit 1; }
install -m 0755 "$TMP/exorails-connect" "$BIN"
printf '  %s✓%s installed %s %s(%s)%s\n' "$ACCENT" "$OFF" "$BIN" "$DIM" "$("$BIN" version)" "$OFF"

if ! id -u "$SVC_USER" >/dev/null 2>&1; then
  useradd --system --no-create-home --home-dir /var/lib/exorails --shell /usr/sbin/nologin "$SVC_USER" 2>/dev/null \
    || adduser --system --no-create-home --home /var/lib/exorails --shell /usr/sbin/nologin "$SVC_USER"
fi
mkdir -p "$CONF_DIR"
chown "$SVC_USER:$SVC_USER" "$CONF_DIR"
chmod 0750 "$CONF_DIR"

if ! fetch "$BASE/exorails-connect.service" "$UNIT" 2>/dev/null; then
  cat > "$UNIT" <<'EOF'
[Unit]
Description=Exorails Connect agent (private network tunnel)
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=exorails
Group=exorails
ExecStart=/usr/local/bin/exorails-connect run --config /etc/exorails/connect.json
Restart=always
RestartSec=3
EnvironmentFile=-/etc/exorails/connect.env
RuntimeDirectory=exorails
RuntimeDirectoryMode=0755
NoNewPrivileges=true
ProtectSystem=strict
ProtectHome=true
PrivateTmp=true
ReadWritePaths=/etc/exorails
LimitNOFILE=65536

[Install]
WantedBy=multi-user.target
EOF
fi
# Self-update: a root timer replaces the binary when a new build is
# published (the service user cannot), restarts the agent and puts the
# previous binary back if the new one fails.
UPDATE_UNIT=/etc/systemd/system/exorails-connect-update.service
UPDATE_TIMER=/etc/systemd/system/exorails-connect-update.timer
if [ -n "$AUTO_UPDATE" ]; then
  if fetch "$BASE/exorails-connect-update.service" "$TMP/update.service" 2>/dev/null && fetch "$BASE/exorails-connect-update.timer" "$TMP/update.timer" 2>/dev/null; then
    install -m 0644 "$TMP/update.service" "$UPDATE_UNIT"
    install -m 0644 "$TMP/update.timer" "$UPDATE_TIMER"
  else
    echo "  (self-update units not published by this server: skipped)"
    AUTO_UPDATE=""
  fi
fi
systemctl daemon-reload
systemctl enable exorails-connect >/dev/null 2>&1 || true
if [ -n "$AUTO_UPDATE" ]; then
  systemctl enable --now exorails-connect-update.timer >/dev/null 2>&1 || true
  step "self-update on (hourly; --no-auto-update to opt out)"
elif [ -f "$UPDATE_TIMER" ]; then
  systemctl disable --now exorails-connect-update.timer >/dev/null 2>&1 || true
  step "self-update off"
fi

if [ -n "$TOKEN" ]; then
  step "enrolling machine"
  NAME_OPT=""
  [ -n "$NAME" ] && NAME_OPT="--name=$NAME"
  # Runs as root: the agent hands the credential to the service user,
  # restarts the unit itself and waits for the tunnel. Handing it a token
  # means "enroll this machine", so a registration nothing uses any more is
  # replaced rather than refused. Nothing is printed after it: its last
  # words send the person back to the console, where routes are declared.
  # shellcheck disable=SC2086
  "$BIN" up --token="$TOKEN" --api="$API" $NAME_OPT $ALLOW_LOOPBACK
else
  if [ -f "$CONF_DIR/connect.json" ]; then
    systemctl restart exorails-connect
    echo "✔ upgraded; the service was restarted (exorails-connect status)"
  else
    cat <<EOF
✔ installed. Enroll this machine with a token from the console
  (a gateway → Private network → Add a machine):

    sudo exorails-connect up --token <token>

  then watch it:  exorails-connect status --watch
EOF
  fi
fi
