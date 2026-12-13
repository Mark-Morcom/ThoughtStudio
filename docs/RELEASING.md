# Releasing Thought Studio

Operational runbook for the snap/flatpak/GitHub release pipeline, distilled
from the 0.27.x release work. Read this before touching the store.

## Snap pipeline

1. `bash build/snap/assemble.sh` — builds the frontend, stamps VERSION into
   the yaml (cache-proof, do not reintroduce craftctl versioning), assembles
   the minimal payload in `build/snap/project/src`
2. `cd build/snap/project && snapcraft` — LXD build. With a warm instance
   ~6 minutes; cold (new base/content snaps) is hours on slow networks.
   Instances survive failures with downloads intact — just rerun.
3. `snapcraft upload --release=edge <file>` — ~90MB, 10-15min on slow uplinks.
   The revision registers even when post-upload "processing" errors.
4. Local test install: `sudo snap install --dangerous <file>` — works over
   an existing install, data in `~/snap/thoughtstudio/` survives.

### Store review traps (costly lessons)

- The dbus slot (`thoughtstudio.SingleInstance`) triggers one manual review,
  ever. It is architecturally mandatory: without it the app cannot even
  claim its single-instance name and fatals at startup. Once granted it is
  a standing approval for all future revisions.
- **NEVER use "Reject and remove from review queue" on a revision whose
  manual review you still want** — rejecting closes the review *request*
  itself, and subsequent uploads are then automatically rejected instead of
  queued. Recovery: the revision page has a "Request manual review" button.
- Automated review failing with `deny-connection constraint` IS the expected
  dbus gate, not a problem.
- Uploading while earlier revisions await review errors with "waiting for
  previous uploads" but still registers the revision.

### Snap confinement facts (hard-won)

- snapd's apparmor only mediates dbusmenu traffic on ayatana-standard paths.
  We carry a wails fork (Mark-Morcom/wails, fix/dbusmenu-ayatana-path)
  serving the tray menu at `/StatusNotifierItem/menu` — upstream PR
  wailsapp/wails#6690. Drop the fork when merged.
- Icons: snapd never copies icons into the system theme. The desktop file
  must use `Icon=${SNAP}/meta/gui/thoughtstudio.png` (firefox pattern).
- Wayland windows present the GtkApplication id, never g_set_prgname, when
  both exist. snapd names desktop files `<snap>_<app>.desktop` which is an
  invalid GTK id — exact matching is impossible; StartupWMClass bridges it.
- `snapcraft` copies `build/snap/project/snap/gui/` into meta/gui — keep it
  in lockstep with the in-snap desktop file (assemble.sh does).

## Flatpak pipeline

```
go build -o bin/thoughtstudio .
flatpak-builder --force-clean --user --repo=build/flatpak/repo build/flatpak/build-dir build/flatpak/com.guavatree.thoughtstudio.yml
flatpak build-bundle build/flatpak/repo bin/thoughtstudio-<ver>-x86_64.flatpak com.guavatree.thoughtstudio
flatpak install --user -y bin/thoughtstudio-<ver>-x86_64.flatpak
```

- The tray works in flatpak; `failed to request name: ServiceUnknown` in the
  log is COSMETIC — the PID-based SNI name claim is optional and correctly
  blocked in sandboxes; registration is object-path based.
- `flatpak enter` shells do NOT inherit the app's dbus policy — testing bus
  behavior through them is a confound. Test the app's own connections.

## GitHub release

`gh release create vX.Y.Z --title "vX.Y.Z" --notes ... <assets>` — attach
both the flatpak bundle and the snap. Tag first: `git tag vX.Y.Z && git push origin vX.Y.Z`.

## Version discipline

- VERSION file is the single source; metainfo release notes per version.
- Never reuse a version number across test iterations once anything is
  uploaded anywhere — revision numbers distinguish store uploads, but
  humans shouldn't have to.
