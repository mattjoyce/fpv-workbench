#!/bin/sh
set -eu

# Pass any non-serve subcommand (e.g. `docker exec ... workbench extract`) straight through.
if [ "$#" -gt 0 ] && [ "$1" != "serve" ]; then
  exec /usr/local/bin/workbench "$@"
fi

DUCTILE_DIR="${DUCTILE_STATE_DIR:-/ductile}"
DUCTILE_CFG="${DUCTILE_CONFIG_FILE:-/etc/ductile/config.yaml}"
DUCTILE_BOOT_CFG="${DUCTILE_BOOTSTRAP_CONFIG_FILE:-/etc/ductile/bootstrap.yaml}"
ADMIN_SOCK="${DUCTILE_ADMIN_SOCK:-/tmp/ductile-admin.sock}"

# Only launch embedded Ductile when /ductile is mounted and writable.
if [ ! -d "$DUCTILE_DIR" ] || [ ! -w "$DUCTILE_DIR" ]; then
  exec /usr/local/bin/workbench "${@:-serve}"
fi

KEY_FILE="$DUCTILE_DIR/age.key"
VAULT_FILE="$DUCTILE_DIR/vault.age"
TOKEN_FILE="$DUCTILE_DIR/api.token"

bootstrap_ductile() {
  echo "workbench-entrypoint: bootstrapping embedded Ductile vault in $DUCTILE_DIR" >&2
  umask 077
  if [ ! -f "$KEY_FILE" ]; then
    /usr/local/bin/ductile secrets keygen --out "$KEY_FILE" >/dev/null
  fi
  ADMIN_TOKEN="$(/usr/local/bin/ductile vault init --vault "$VAULT_FILE" --key "$KEY_FILE")"
  rm -f "$ADMIN_SOCK"
  /usr/local/bin/ductile system start --config "$DUCTILE_BOOT_CFG" >/tmp/ductile-boot.log 2>&1 &
  BOOT_PID=$!

  i=0
  while [ ! -S "$ADMIN_SOCK" ]; do
    if ! kill -0 "$BOOT_PID" 2>/dev/null; then
      echo "workbench-entrypoint: bootstrap ductile exited unexpectedly:" >&2
      cat /tmp/ductile-boot.log >&2 || true
      exit 1
    fi
    i=$((i + 1))
    if [ "$i" -gt 100 ]; then
      echo "workbench-entrypoint: timed out waiting for $ADMIN_SOCK" >&2
      kill -TERM "$BOOT_PID" 2>/dev/null || true
      exit 1
    fi
    sleep 0.1
  done

  API_TOKEN="$(od -An -tx1 -N32 /dev/urandom | tr -d ' \n')"
  printf '%s' "$API_TOKEN" | /usr/local/bin/ductile vault set     --api-url "unix://$ADMIN_SOCK"     --token "$ADMIN_TOKEN"     --name workbench-api-token     --pattern manual >/dev/null
  printf '%s\n' "$API_TOKEN" > "$TOKEN_FILE"
  chmod 0600 "$TOKEN_FILE"

  kill -TERM "$BOOT_PID" 2>/dev/null || true
  wait "$BOOT_PID" 2>/dev/null || true
  rm -f "$ADMIN_SOCK" /tmp/ductile-boot.log
}

if [ ! -f "$VAULT_FILE" ]; then
  bootstrap_ductile
elif [ ! -f "$TOKEN_FILE" ]; then
  umask 077
  /usr/local/bin/ductile vault get --config "$DUCTILE_CFG" --name workbench-api-token > "$TOKEN_FILE"
  chmod 0600 "$TOKEN_FILE"
fi

# Ductile checks its config and plugins against a .checksums file beside the config
# every minute. The plugin entries are keyed by this machine's vault, so the file
# cannot be built into the image, and /etc is read-only. The config is copied to /tmp
# and locked there on each start. The plugins stay in /etc (/tmp is mounted noexec).
LOCKED_DIR=/tmp/ductile-config
if mkdir -p "$LOCKED_DIR" \
  && cp "$DUCTILE_CFG" "$LOCKED_DIR/config.yaml" \
  && timeout 20 /usr/local/bin/ductile config lock --config "$LOCKED_DIR/config.yaml" >/dev/null \
  && timeout 20 /usr/local/bin/ductile plugin lock workbench --config "$LOCKED_DIR/config.yaml" >/dev/null; then
  DUCTILE_CFG="$LOCKED_DIR/config.yaml"
else
  echo "workbench-entrypoint: could not lock the Ductile config; starting it unlocked" >&2
fi

/usr/local/bin/ductile system start --config "$DUCTILE_CFG" &
DUCTILE_PID=$!

# The steps above make secrets, with umask 077. What the workbench writes to the
# share (anam/out) must be readable from the other machines.
umask 022

/usr/local/bin/workbench "${@:-serve}" &
WB_PID=$!

stop_all() {
  kill -TERM "$WB_PID" 2>/dev/null || true
  kill -TERM "$DUCTILE_PID" 2>/dev/null || true
}
trap stop_all TERM INT

set +e
wait "$WB_PID"
WB_EXIT=$?
kill -TERM "$DUCTILE_PID" 2>/dev/null || true
wait "$DUCTILE_PID" 2>/dev/null || true
exit "$WB_EXIT"
