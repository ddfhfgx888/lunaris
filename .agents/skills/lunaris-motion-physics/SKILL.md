---
name: lunaris-motion-physics
description: >-
  Motion choreography, spring physics, micro-interactions, hover-intent flyouts, and reduced-motion skill for Lunaris across Web, Desktop, and Android.
  Synthesized from Emil Kowalski (animations.dev), Rauno Freiberg, Apple HIG springs, Framer Motion, Vaul, and Sonner.
  Activate when tuning transitions, popovers, drawers, composer feedback, thinking states, or tactile interactions.
---

# Lunaris Motion Physics & Micro-Interactions

Motion in Lunaris follows the **Invisible Details** philosophy: tactile, interruptible, spatially grounded, and never sluggish.

---

## 1. Core Principles (Restraint First)

1. **Zero Lag on High-Frequency Actions**: Typing, toggling checkboxes, switching sidebar conversations, or triggering keyboard shortcuts (`Ctrl+K`, `Ctrl+,`) must feel instant (`<= 120ms` color/opacity transition, never heavy slide/bounce animations).
2. **Spatial Continuity (Origin-Aware)**: Popovers, menus, and tooltips MUST scale from their exact trigger edge (`transformOrigin: 'top left' | 'bottom left' | 'top right'`, `scale: 0.96 -> 1`, `opacity: 0 -> 1`, `140ms ease-out`).
3. **Snappy Exits, Organic Entrances**: Entrances use smooth deceleration (`cubic-bezier(0.23, 1, 0.32, 1)`, `150–200ms` or critically-damped springs); exits are faster (`100–130ms`) so old chrome gets out of the way immediately.
4. **GPU-Composited Properties Only**: Animate strictly `transform`, `opacity`, and `filter` (never `width`, `height`, `top`, `left` during hot loops, except controlled `AnimatePresence` accordion disclosures).

---

## 2. Canonical Curves & Durations

| Interaction | Web CSS / Motion | Android Compose |
| :--- | :--- | :--- |
| **Button / Row Press** | `active:scale-[0.97]` (`100ms`, `--lx-ease-out`) | `Springs.press()` (`0.12f, bounce=0f`, `scale=0.97f`) |
| **Menu / Popover Open** | `scale(0.96->1)` + `opacity(0->1)`, `140ms`, `--lx-ease-out` | `tween(150, easeOut)` |
| **Modal / Dialog** | `scale(0.97->1)` + `y(6->0)` + `opacity(0->1)`, `180ms` | `tween(180, easeOut)` |
| **Drawer / Sheet** | `cubic-bezier(0.32, 0.72, 0, 1)`, `280–320ms` | `Springs.gesture()` (`0.3f, bounce=0.12f`) |
| **Toggle Thumb** | `translateX(18px)`, `160ms`, `--lx-ease-out` | `animateFloatAsState(18f, tween(160, easeOut))` |
| **Greeting / Message Fade** | `y(4px->0)` + `opacity(0->1)`, `180–220ms` | `fadeIn(tween(180))` |
| **Composer Focus Ring** | `border-color, box-shadow`, `150ms`, `--lx-ease-out` | `animateColorAsState(tween(150))` |

---

## 3. Hover-Intent & Submenu Flyout Engineering

When a menu opens a side flyout on hover (e.g. `PlusMenu.tsx`):
- **Single Shared Close Timer**: NEVER allocate independent per-row `setTimeout` refs. Moving from Row A to Row B MUST cancel Row A's pending close timer immediately, and close callbacks must guard `cur === expectedId`.
- **Transparent Hover Bridge**: Attach an invisible `12px`-wide bridge strip (`-left-3` / `-right-3`, `inset-y-0`) between the parent menu and flyout panel so horizontal or diagonal pointer motion across the gap never fires a false `mouseleave`.
- **Grace Period on Neighboring Non-Sub Rows**: Non-submenu rows use a `120–150ms` close delay instead of instant `setSub('')` so diagonal pointer trajectories into a flyout remain rock-solid.

---

## 4. Mandatory `prefers-reduced-motion` Degradation

- Every `motion.*` transition MUST read `useReducedMotion()` (Web) or `LocalReduceMotion.current` (Android).
- When reduced motion is active: strip all `x`, `y`, `scale`, and continuous pulse/orbit animations; retain a gentle `80–120ms` opacity fade (or `0.78` opacity press state) so interactive feedback is never lost.
