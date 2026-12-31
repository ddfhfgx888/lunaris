---
name: verify-before-ship
description: >-
  Mandatory end-to-end runtime, log, and visual verification checklist for Lunaris Web, Android, Desktop, and Go backend changes.
  Use before claiming any UI, WebView, rendering, or client/server fix is complete, and before publishing a release.
---

# Verify-Before-Ship Runbook

Never report a UI, rendering, or runtime fix as complete until the applicable gates below have passed with real runtime evidence (logs + visually inspected screenshots).

## Gate 1 — Automated Tests & Builds

Cross-Platform Parity Checklist: confirm every shared contract, UX flow, or bug fix has been checked and aligned across Web (`packages/ui/`, `web/`), Desktop (`windows/desktop/`), Android (`android/`), CLI (`cli/`), and Go Backend (`server/`), or note explicitly why a platform is N/A.

- **Backend**: `go vet ./...` and `go test ./internal/...`
- **Web / UI**: `npm run i18n:check` and `npm run build:web`
- **Android**: `./gradlew :app:testDebugUnitTest`

## Gate 2 — Browser Visual & Console Verification

Run [scripts/inspect-web.mjs](./scripts/inspect-web.mjs) against the target URL(s) (set `CHROME_PATH` if Chrome is in a custom location):

```bash
node .agents/skills/verify-before-ship/scripts/inspect-web.mjs ./tmp-inspect "http://localhost:5173/..."
```

Confirm:
1. `NET_ERRORS: []`
2. Zero uncaught exceptions or repeated WebGL warnings in `CONSOLE_LOGS`
3. Open every generated `web-inspect-*.png` and verify layout and rendering visually.

## Gate 3 — Android Device / Emulator Verification

1. Confirm device online: `adb devices` and `adb shell getprop sys.boot_completed` (`1`).
2. Install built APK (`adb install -r ...`), clear logcat (`adb logcat -c`), launch the app, and exercise the changed flow.
3. Pull and visually inspect `adb shell screencap -p /sdcard/verify.png && adb pull /sdcard/verify.png`.
4. Check `adb logcat -d` for crashes, WebView/Chromium errors, and GL errors.
   - Note: Never set `webView.setLayerType(View.LAYER_TYPE_HARDWARE, null)` on an Android `WebView` inside Compose `AndroidView`; keep default `LAYER_TYPE_NONE` so Chromium's `DrawFunctor` composites properly.
