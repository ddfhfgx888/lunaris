# Verification & Release Rules (Always-On)

These rules apply to all UI, Web, Desktop, Android, WebView, and Backend changes in this repository.

## Zero Unverified Shipping

- Never claim a UI, layout, WebView, WebGL, or client runtime fix is complete based solely on compilation or static reading.
- Before claiming a fix works or publishing a release, follow `.agents/skills/verify-before-ship/SKILL.md`:
  1. Run automated checks (`go vet`, `go test`, `npm run i18n:check`, `npm run build:web`, `./gradlew :app:testDebugUnitTest`).
  2. For Web / WebView UI changes: launch headless Chrome via CDP (`.agents/skills/verify-before-ship/scripts/inspect-web.mjs`), check console/network errors, and visually inspect the rendered PNG screenshot.
  3. For Android changes: install the built APK on a real device or Android emulator (`adb install -r`), navigate to the changed flow, inspect `adb logcat`, capture `adb shell screencap -p`, and visually inspect the screenshot.
- If a test environment is unavailable or blocked, report the exact blocker honestly instead of claiming unverified behavior as fixed.

## Cross-Platform Parity Rule

- For any feature, bug fix, SSE/API contract change, UX/composer interaction, sidebar/navigation change, or risk/auth update made on one client, explicitly check and evaluate **all other applicable clients** in the same task:
  - Web (`packages/ui/`, `web/`)
  - Desktop (`windows/desktop/` sharing `packages/ui/`)
  - Android (`android/`)
  - CLI (`cli/`)
  - Go Backend (`server/`)
- Either implement matching parity across all affected clients in the same commit/deploy, or explicitly document why a platform is not applicable. Never leave one client inconsistent or broken on a shared protocol/UX flow.
