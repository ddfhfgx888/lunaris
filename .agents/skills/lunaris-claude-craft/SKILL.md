---
name: lunaris-claude-craft
description: >-
  Master UI aesthetic, static visual craft, editorial typography, surface hierarchy, and anti-slop skill for Lunaris across Web, Desktop (Electron), and Android (Compose).
  Synthesized from 56+ UI/UX/Motion/SVG/Layout skills (Anthropic frontend-design, UI/UX Pro Max, Taste Skill, Linear, Vercel Web Interface Guidelines, Refactoring UI, Apple HIG, Emil Kowalski, Rauno Freiberg, Lucide/Heroicons/SVGO).
  Activate before designing, beautifying, or auditing ANY Lunaris screen while strictly preserving existing app features and theme tokens.
---

# Lunaris Claude Craft — Master Visual Design Skill

This is the master skill of the **Lunaris 4-Skill UI Craft Suite** (synthesized, deduplicated, and split from **56+ UI/design/motion/SVG/layout skills & references**):

- **`lunaris-claude-craft`** (this skill): Static visual craft, surface elevation, tonal harmony, editorial typography, optical alignment, anti-slop guardrails.
- **`lunaris-motion-physics`**: Spring physics, micro-interactions, hover-intent flyouts, GPU-only choreography, reduced-motion fallbacks.
- **`lunaris-svg-iconography`**: Precision SVG grid discipline, editorial geometric emblems, empty-state vector marks, icon optical balance & accessibility.
- **`lunaris-layout-density`**: Claude sidebar/composer proportions, golden reading measure, compact grouped lists, mobile/desktop cross-platform spatial budgets.

> **Golden Invariant**: Beautification MUST NEVER alter, remove, or break existing features, user flows, or the project's warm light/dark theme tokens (`--lx-*` / `LunarisColors`).

---

## 1. Source Taxonomy (56 Synthesized UI Skills & Systems)

1. **Static Visual & Anti-Slop (18)**: Anthropic `frontend-design`, `ui-ux-pro-max`, `taste-skill` (`design-taste-frontend`), `awesome-claude-design`, `awesome-claude-design-skills`, Anthropic Claude Editorial Palette, Linear Design System, Stripe UI Polish, Refactoring UI, Vercel Web Interface Guidelines, Apple Human Interface Guidelines (HIG), Radix/shadcn Surface Discipline, Ring-Border Elevation, APCA/WCAG 4.5:1 Contrast, Editorial Newsreader/Inter Pairing, CJK Optical Weight Calibration, `tabular-nums` Numeric Alignment, Zero-Clashing Tonal Restraint.
2. **Motion & Interaction Physics (14)**: Emil Kowalski `animations.dev`, Rauno Freiberg `Invisible Details` & `Devouring Details`, Apple HIG Spring Damping, Framer Motion / `motion/react` `AnimatePresence` + `layout`, `Vaul` Velocity Drawers, `Sonner` Stacked Toasts, Origin-Aware Popover Scaling, Shared Hover-Intent Submenu Bridge, High-Frequency Zero-Lag Restraint, Tactile Press Scale (`0.97` / `0.985`), Staggered Quiet Entrances, GPU-Only `transform`/`opacity` Discipline, `prefers-reduced-motion` Degradation, Android Compose Spring Parity.
3. **SVG & Iconography (12)**: Lucide 24px Integer Grid, Heroicons Outline/Micro Weight Cuts, Phosphor Optical Balance, SVGO Clean Path Authoring, `currentColor` Semantic Inheritance, `vector-effect="non-scaling-stroke"`, ±1px Optical Centering Rule, Claude Terracotta Starburst/Editorial Emblems, Minimal Empty-State Line Marks, File-Type Vector Badges, GPU-Composited SVG Orbit/Waveform Loaders, Semantic ARIA Icon Rules.
4. **Spatial Layout & Ergonomics (12)**: 4pt/8pt Spatial Rhythm, Golden Editorial Measure (`68ch` / `720–740px`), Claude Sidebar Proportions, Single-Line Account Footer & Quiet Top Plan Pill, Split-Pane Artifact/Preview Workspace, Grouped Settings List Density (`48–52px` rows), Single-Layer Minimalist Inputs (`44px` / `10px`), Slim `42×24` Borderless Toggle Switches, `5px` Monochromatic Dual-Capsule Quota Bars, Mobile `44–48dp` Touch Ergonomics inside `14dp` Cards, Safe-Area Insets, Actionable Zero-Dead-End Empty States.

---

## 2. Static Visual Craft & Surface Hierarchy

### Warm Paper & Espresso Canvas (Preserving `--lx-*` Tokens)
- **Never introduce cold blue-grays (`#f1f5f9`, `#0f172a`) or neon-tech purple/cyan gradients.**
- **Surface Depth via Hairline Rings**:
  - Light cards/containers: `border: 1px solid rgba(20, 20, 19, 0.08)` (`var(--lx-border)`), crisp inner highlight or whisper-soft elevation (`0 1px 2px rgba(20, 20, 19, 0.03)`).
  - Dark cards/containers: `border: 1px solid rgba(255, 255, 255, 0.09)` + subtle top hairline sheen (`inset 0 1px 0 rgba(255, 255, 255, 0.04)`) so surfaces separate cleanly without muddy drop shadows.
- **Tonal Harmony (Zero Clashing Accents)**:
  - Primary ink (`--lx-text`) carries structure; warm terracotta (`--lx-accent`: `#D97757` / `#E08A6A`) is reserved for deliberate focus, active states, send CTA, and soft-tinted boost accents (`#F4EFEA` / `#9A4D33` light, `rgba(224,138,106,0.14)` / `#E8A890` dark).
  - **Explicitly Banned**: Red/terracotta paired next to saturated emerald green; heavy multi-color gradient borders; puffy `24px+` card radii; double-nested bordered inputs.

### Editorial Typography & Optical Precision
- **Headings & Greeting**: `Newsreader` serif for Latin paired with balanced medium sans (`LxGreetingCJK`) for CJK, tight negative tracking (`-0.015em` to `-0.02em`), `text-wrap: balance`.
- **Size Down, Weight Up for Dense UI**: Compact `12.5px–14px` labels at `500–520` weight keep controls razor-sharp and refined instead of oversized and clunky.
- **Mandatory `tabular-nums`**: Apply `.lx-num` / `tabular-nums` (Web) and `fontFeatureSettings = "tnum"` (Android) on every percentage, timer, date, badge count, and table metric.
- **Optical Alignment**: Nudge asymmetric icons (chevrons, send arrows, play icons) by `±1px` where optical center differs from bounding-box center.

---

## 3. Anti-Slop Quality Audit Checklist

Before declaring any UI beautification done:
1. Does it look like **Anthropic Claude × Linear** (calm, warm, razor-crisp, zero clutter) rather than generic boilerplate?
2. Are **all** original features, routes, shortcuts, and theme modes (`light` / `dark` / `system`) 100% preserved?
3. Are card radii `12–16px`, borders hairline `1px`, buttons slim (`36–44px`), toggles `42×24px`, and progress bars `4–6px`?
4. Has the rendered UI been visually inspected via real headless Chrome CDP and/or Android emulator screenshots (`verify-before-ship`)?
