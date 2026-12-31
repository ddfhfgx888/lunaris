---
name: lunaris-svg-iconography
description: >-
  Precision SVG authoring, optical iconography, Claude-style geometric editorial emblems, empty-state vector marks, and ARIA accessibility skill for Lunaris across Web, Desktop, and Android.
  Synthesized from Lucide, Heroicons, Phosphor, SVGO, and Anthropic editorial vector craft.
  Activate when creating or refining inline SVGs, brand/greeting emblems, icons, empty states, file badges, or animated loaders.
---

# Lunaris SVG Craft & Editorial Iconography

Icons and vector marks in Lunaris provide warm editorial character with mathematical crispness — zero blurry rasters, zero bloated SVG exports.

---

## 1. Mathematical Grid & Stroke Discipline

- **24×24 Integer `viewBox`**: Author UI icons on `viewBox="0 0 24 24"` with a `2px` inner safe margin (`2..22`) so strokes never clip.
- **Unified Stroke Weight**:
  - Standard nav/action icons (`16–18px`): `strokeWidth={1.6}`–`1.7` (Lucide).
  - Micro indicators (`12–14px`): `strokeWidth={1.75}`–`1.85` to stay crisp at small sizes.
  - Editorial emblems (`28–44px`): refined organic geometry or `1.5px` balanced strokes with `strokeLinecap="round"` and `strokeLinejoin="round"`.
- **Semantic Color Inheritance**: Always use `currentColor` (or CSS tokens like `var(--lx-accent)` for brand accents); NEVER hardcode `#000` or `#fff` in reusable icons.
- **Responsive Strokes**: Use `vector-effect="non-scaling-stroke"` on decorative dividers, sparklines, or fluidly scaled vector frames.

---

## 2. Claude Editorial Geometric Emblems & Empty States

- **Greeting / Brand Spark Emblem**: Inspired by Anthropic Claude's warm terracotta starburst (`#D97757` / `var(--lx-accent)`), render a bespoke, ultra-clean radial/orbital SVG emblem (`26–30px`) beside empty-chat greetings (and subtle `24px` warm mark in empty states) — lightweight inline `<svg>`, zero network fetches, crisp at any DPR.
- **Minimal Editorial Empty States**:
  - Never leave bare 1-line unstyled text on major pages (Projects, Artifacts, Hosted Sites, Skills, Connectors).
  - Pair a quiet `36–40px` hairline vector mark (`stroke="currentColor"`, `opacity: 0.45`, subtle terracotta accent dot) with a concise title (`15px font-medium`), one-line helper (`13px text-muted`), and primary action CTA.
- **Animated SVG Loaders**: Keep animations GPU-only (`transform: rotate/scale`, `opacity`), e.g. Lunaris dual-orbit thinking indicator and subtle greeting spark settle (`reduced-motion` static fallback).

---

## 3. SVGO Hygiene & Accessibility Rules

- **Clean Hand-Crafted Markup**: Zero editor metadata (`xmlns:xlink`, Figma comments, empty `<g>`, 6-decimal floats); round coordinates to `<= 2` decimal places.
- **Mandatory ARIA Semantics**:
  - Decorative icons accompanying visible labels MUST set `aria-hidden="true"` (and `focusable="false"` where applicable).
  - Standalone icon-only buttons MUST provide `aria-label` on the parent `<button>` and `aria-hidden="true"` on the child `<svg>`.
  - Meaningful standalone illustrations/charts use `role="img"` with an explicit `aria-label`.
