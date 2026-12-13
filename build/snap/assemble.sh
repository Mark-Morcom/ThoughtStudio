#!/bin/bash
# Assembles a minimal snap build tree at build/snap/project/src.
# Snapcraft copies whatever is in the project into the build VM, so we
# keep the payload to exactly what the compile needs (~20MB not 1.9GB).
set -euo pipefail
cd "$(dirname "$0")/../.."

echo "== building frontend =="
(cd frontend && pnpm build)

SRC=build/snap/project/src
rm -rf "$SRC"
mkdir -p "$SRC/frontend"

# Stamp the version into the yaml itself: snapcraft caches the pull step, so
# craftctl-based versioning silently goes stale on rebuilds.
sed -i "/^version: /d" build/snap/project/snapcraft.yaml
sed -i "/^base: /a version: '$(cat VERSION)'" build/snap/project/snapcraft.yaml
echo "== copying go module + assets =="
cp go.mod go.sum main.go app.go VERSION "$SRC/"
cp -a internal "$SRC/internal"
cp -a frontend/dist "$SRC/frontend/dist"
# any other go files at root
for f in *.go; do [ "$f" != main.go ] && [ "$f" != app.go ] && cp "$f" "$SRC/" 2>/dev/null || true; done
cp build/appicon.png "$SRC/appicon.png"
mkdir -p "$SRC/build"
cp build/thoughtcompass-icon.png "$SRC/build/" 2>/dev/null || true
cp build/snap/gui/thoughtstudio.desktop "$SRC/thoughtstudio.desktop"
# snap/gui lands in meta/gui inside the snap — the desktop file snapd rewrites
# for the host. Keep it in lockstep with the in-snap copy.
cp build/snap/gui/thoughtstudio.desktop build/snap/project/snap/gui/thoughtstudio.desktop
echo "== payload size =="
du -sh "$SRC"
