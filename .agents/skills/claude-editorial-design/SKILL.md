---
name: claude-editorial-design
description: >-
  Anthropic Claude Editorial × Linear Precision design system skill for Lunaris across Web, Desktop (Electron), and Android (Compose).
  Activate whenever designing, refactoring, or auditing UI surfaces (Billing, Usage, Settings, Auth, Sidebar, Composer, Cards, Progress Bars, Toggles, Menus).
---

# Claude Editorial × Linear Precision Design System

This skill defines the unified visual language for **Lunaris** across **Web (`packages/ui/`, `web/`)**, **Desktop (`windows/desktop/`)**, and **Android (`android/`)**. It synthesizes Anthropic Claude's warm editorial restraint with Linear's mathematical UI precision and our project's reference artifacts.

---

## 1. Design Philosophy & Reference Anchors

- **Warm Paper, Never Sterile Tech**: Light canvas is warm parchment (`#FAF9F6` / `#F5F4ED`), dark canvas is warm espresso-charcoal (`#1F1E1C` / `#191817`), never blinding `#FFFFFF` or harsh blue-black `#000000`.
- **Editorial Calm × Linear Tightness**: Generous outer breathing room around quiet, crisp, tightly-calibrated components. Depth comes from **hairline borders** (`1px` / `0.5dp–1dp`), never bloated `24px+` puffy cards or heavy drop shadows.
- **Tonal Monochromatic Discipline**: **Zero clashing red-green / neon-tech combinations.** Primary actions and progress bars stay strictly inside the warm charcoal + muted terracotta tonal family.
- **Project Reference Anchors**:
  - Claude official Web/Desktop dark shell (compact `Free 套餐 · 升级` pill, quiet 1-line sidebar footer, sleek dark rounded composer with inline mode toggle).
  - Handwritten product spec §2b (`[原有] [添加(临时)]` dual-capsule horizontal quota bar with remaining `%`, reset hint, usage region, and zero raw dollar/token deduction exposure).
  - Mobile Billing / Settings compact density spec (16px page/card margins, 14–16px card radius, 42–44px buttons, 42×24 slim switches, 4–6px progress tracks).

---

## 2. Canonical Color Tokens

| Semantic Role | Light Mode | Dark Mode | Usage |
| :--- | :--- | :--- | :--- |
| **Canvas (`bg`)** | `#FAF9F6` | `#1F1E1C` | Page background |
| **Surface (`surface`)** | `#FFFFFF` | `#2A2926` | Primary cards & grouped rows |
| **Sidebar (`sidebar`)** | `#F4F3EE` | `#191817` | Left navigation rail |
| **Primary Ink (`text` / `ink`)** | `#141413` / `#1F1E1D` | `#ECEBE6` | Headings, primary CTA, base progress fill |
| **Secondary Text (`text2`)** | `#5F5D59` | `#A8A6A0` | Subtitles, secondary labels |
| **Muted Text (`text3`)** | `#7A7772` | `#807E78` | Section labels, timestamps, reset hints |
| **Terracotta Accent (`accent`)** | `#D97757` / `#C96442` | `#E08A6A` | Restrained focus, boost capsule, active toggles |
| **Soft Boost Tint** | `#E5A894` (track `#F4EFEA`) | `#E08A6A` @ 58% (track `rgba(224,138,106,0.14)`) | Temporary quota doubling/boost segment |
| **Boost Badge** | bg `#F4EFEA` · fg `#9A4D33` · border `rgba(154,77,51,0.18)` | bg `rgba(224,138,106,0.14)` · fg `#E8A890` | Compact `2× 限时翻倍` hairline badge |
| **Hairline Border (`line`)** | `rgba(20, 20, 19, 0.08)` | `rgba(255, 255, 255, 0.08)` | Card & grouped list borders |
| **Progress Track** | `rgba(20, 20, 19, 0.06)` | `rgba(255, 255, 255, 0.08)` | Slim 4–6px quota bar background |

---

## 3. Typography & Numeric Precision

- **Display / Brand Headings**: Serif (`Newsreader` for Latin, crisp system sans for CJK).
- **UI Typography Scale (Mobile & Compact Panels)**:
  - **Nav Bar Title**: `16px` / `16sp`, `font-medium` (`500`).
  - **Card Primary Title (e.g. Plan Name `Elite`)**: `20px` / `20sp`, `font-semibold` (`600`), tight tracking (`-0.015em`).
  - **Section Label (e.g. `额外用量` / `套餐限制` / `兑换码`)**: `12px` / `12sp`, `text-muted` (`#7A7772`), `font-medium`.
  - **Row / Switch / Button Label**: `14px` / `14sp`, `font-medium` (`500`).
  - **Secondary Helper / Percentage / Reset Hint**: `12px` / `12sp` (micro captions `11px`–`11.5px`).
- **Mandatory Numeric Alignment**: ALL percentages, counters, dates, and limits MUST use tabular numerals (`tabular-nums` on Web/CSS, `fontFeatureSettings = "tnum"` on Android Compose).

---

## 4. Layout, Radius & Component Budgets

| Element | Strict Specification | Explicitly Banned |
| :--- | :--- | :--- |
| **Page Horizontal Padding** | `16px` / `16.dp` | `24dp+` cramped narrow columns |
| **Card Internal Padding** | `16px` / `16.dp` (never `> 20px`) | `24dp` bloated card interiors |
| **Card Corner Radius** | `14px`–`16px` (`14.dp`–`16.dp`) | `22dp`–`28dp` fat puffy cards |
| **Card Elevation / Border** | Flat `0dp` + hairline `1px` `rgba(20,20,19,0.08)` | Heavy blurry drop shadows |
| **Grouped List Row** | Compact `48dp`–`52dp` height, `0.5dp` divider | Wrapping every single row in separate thick cards |
| **Primary CTA Button** | Height `42px`–`44px`, radius `10px`–`12px`, `14px font-medium` | `48dp+` full-pill (`CircleShape`) fat black blobs |
| **Single-Layer Input** | Height `44px`, radius `10px`, single hairline border | Double-nested bordered input inside bordered card |
| **Toggle Switch** | `42px × 24px` (`42.dp × 24.dp`), borderless track, pure white `20px` thumb with light shadow, ON = `#141413` or `#D97757` | Default Material 3 thick-outline chunky switch (`52×32`) |
| **Quota Progress Bar** | Height `4px`–`6px` (`5.dp`), `rounded-full`, separated `[原有] [翻倍]` capsules (`5px` gap) | Thick `10px–12px` bars; **red + green clashing fills** |

---

## 5. Quota & Billing Information Density Rules (All User Clients)

1. **Zero Raw Usage Exposure on End-User Clients**: Never display raw dollar costs, per-request token counts, billing deduction ledgers, or implicit admin quota scales (`QuotaScale`) in user-facing Usage, Billing, Gallery, Sidebar, or Agent Token views.
2. **Exact 3-Line Quota Block**:
   - **Line 1**: Left `5 小时配额` / `7 天配额` + small hairline badge `2× 限时翻倍` (`11px`, `h-5`, `#F4EFEA` / `#9A4D33`); right `剩余 100%` (`tabular-nums`).
   - **Line 2**: Slim `5px` (`5.dp`) rounded-full bar — when temporary boost is active, render two separated rounded capsules: base (`#141413` / `#ECEBE6` dark) + soft warm boost (`#D97757` / `#E5A894`).
   - **Line 3**: Single ultra-clean `11.5px` muted line: `翻倍加成至 MM-DD · MM-DD HH:mm 重置` (or `已用 X% · MM-DD HH:mm 重置`).
3. **Cross-Platform Parity**: Every visual update to Billing, Usage, Quota Bars, Switches, or Menus MUST be applied symmetrically across Web (`packages/ui/`), Desktop (`windows/desktop/`), and Android (`android/`), and visually verified via headless Chrome CDP + Android emulator screenshots (`verify-before-ship`).
