#!/bin/bash
# Generates a go-build overlay that moves the wails systemtray dbusmenu object
# from /StatusNotifierMenu to /StatusNotifierItem/menu. Snapd's strict-mode
# apparmor rules for desktop snaps permit the ayatana-style path but not the
# bare one, so confined apps otherwise get a dead tray menu. Flatpak does not
# mediate object paths and is unaffected either way. Version-adaptive: the
# patched file is copied fresh from whatever wails release go resolves.
set -euo pipefail
cd "$(dirname "$0")/../.."

MODFILE=$(go list -m -f '{{.Dir}}' github.com/wailsapp/wails/v3)/pkg/application/systemtray_linux.go
OUT=build/wails-overlay/out
mkdir -p "$OUT"
cp "$MODFILE" "$OUT/systemtray_linux.go"
chmod +w "$OUT/systemtray_linux.go"
sed -i 's|menuPath = "/StatusNotifierMenu"|menuPath = "/StatusNotifierItem/menu"|' "$OUT/systemtray_linux.go"
grep -q 'StatusNotifierItem/menu' "$OUT/systemtray_linux.go" || { echo "overlay patch failed to apply" >&2; exit 1; }
python3 - "$MODFILE" "$PWD/$OUT/systemtray_linux.go" > "$OUT/overlay.json" <<'PY'
import json, sys
print(json.dumps({"Replace": {sys.argv[1]: sys.argv[2]}}))
PY
echo "$OUT/overlay.json"
