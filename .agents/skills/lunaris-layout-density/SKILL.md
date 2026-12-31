---
name: lunaris-layout-density
description: >-
  Spatial layout rhythm, Claude sidebar/composer ergonomics, responsive grids, grouped settings lists, and cross-platform density budgets for Lunaris across Web, Desktop, and Android.
  Synthesized from Claude Web/Mobile, Linear, Apple HIG, Material 3 ergonomics, and Refactoring UI.
  Activate when structuring sidebars, headers, composers, settings screens, billing/usage cards, split panes, or mobile touch targets.
---

# Lunaris Layout Rhythm & Cross-Platform Density

This skill codifies the exact spatial proportions that make Lunaris feel unmistakably **Claude-refined and Linear-tight** on both large screens and phones.

---

## 1. Web & Desktop Shell Proportions (Claude Reference Parity)

- **Left Sidebar (`Sidebar.tsx`)**:
  - Width: sleek `260px` (`--lx-sidebar-w`), collapsed rail `52–56px`.
  - Navigation rows: compact `h-[32px]` (`13.5px`), `gap-2.5`, crisp `16px` `strokeWidth={1.65}` icons, `rounded-lg`.
  - Section labels (`已置顶` / `最近`): quiet `11.5px` muted (`--lx-text-3`), tight `mb-2.5`.
  - **Single-Line Claude Account Footer**: One quiet, ultra-clean row (`h-10`, `Avatar(24)` + `name` + muted `· Plan` inline text + chevron) — NEVER stack redundant bulky upgrade banners or noisy progress bars above the footer! Surface Free-tier upgrade as a quiet top-center pill (`Free 套餐 · 升级`) on the chat canvas, and keep full subscription & quota entries inside the account menu.
- **Chat Canvas & Reading Measure**:
  - Golden reading width: `720px–740px` (`--lx-chat-max`), wide mode `880px`.
  - Empty state vertical balance: greeting + warm terracotta editorial emblem optically centered slightly above vertical midpoint (`flex-[4.5]` top / `flex-[5.5]` bottom) with a crisp `max-w-[672px]` composer directly beneath.
- **Composer Shell (`Composer.tsx`)**:
  - Rounded `18px–20px`, crisp hairline border (`--lx-border-strong`), whisper-soft ambient shadow (`0 2px 10px rgba(20,20,19,0.035)`), smooth focus lift.
  - Balanced action bar: left `+` & active chips, right compact model/permission selectors + voice + tactile send button.

---

## 2. Settings, Billing & Mobile Density Budgets

| Surface / Control | Strict Spec (Web / Desktop / Android) |
| :--- | :--- |
| **Mobile Page Horizontal Margin** | `16px` / `16.dp` (`px-4` / `Space.s4`) |
| **Card Padding & Radius** | `16px` / `16.dp` padding (never `> 20px`), `14px` / `14.dp` radius, `1px`/`1.dp` hairline border `rgba(20,20,19,0.08)` |
| **Grouped List Rows** | `48–50dp` height on mobile, `34–40px` on desktop, `0.5dp` / `1px` hairline separators |
| **Primary CTA Button** | Height `42–44px` (`43.dp` mobile), radius `10–12px` (`11.dp`), `14px font-medium` (no puffy full-pill blobs) |
| **Minimalist Input** | Single-layer `44px` (`44.dp`) height, `10px` (`10.dp`) radius, never nested inside another bordered card |
| **Toggle Switch** | Borderless `42×24px` (`42.dp × 24.dp`), pure white `20px` thumb with light shadow |
| **Quota Bar Block** | Strict 3 lines: (1) Title + `20px` hairline badge + right `剩余 XX%`, (2) `5px` dual-capsule monochromatic/warm bar, (3) single `11.5px` muted date/reset line |

---

## 3. Responsive & Safe-Area Invariants

- Always respect `env(safe-area-inset-*)` (Web/PWA) and `statusBarsPadding()` / `navigationBarsPadding()` / `imePadding()` (Android).
- Maintain `>= 44dp` tap targets on mobile touch controls while keeping visual chrome slim and refined.
- Never allow horizontal scrollbars on narrow viewports (`375px` mobile Web / `360–412dp` Android); gracefully clamp popovers and sheets within viewport bounds.
