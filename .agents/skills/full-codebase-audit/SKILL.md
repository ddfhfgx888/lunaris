---
name: full-codebase-audit
description: >-
  Comprehensive full-stack code audit runbook for Lunaris (Go backend, React Web/UI, Electron Desktop/CLI, Kotlin Android, and Deploy/Infra).
  Use when performing a deep audit for security flaws, runtime bugs, stubbed or unfinished features, API contract drift, and prioritized engineering additions.
---

# Lunaris Full-Codebase Audit Runbook

Execute a structured, evidence-backed audit across all subsystems before writing fixes. Every finding MUST cite exact file paths, line numbers, and concrete failure/reproduction mechanics — never speculate.

## 1. Audit Dimensions (Apply to Every Subsystem)

1. **P0 Critical Security & Data-Integrity**:
   - Auth/RBAC/IDOR/tenant isolation bypasses, SSRF, SQL/command/path injection, XSS/iframe sandbox escapes, secret exposure, broken cryptographic/signature checks.
2. **P1 Runtime Bugs & Broken Contracts**:
   - Crashes, deadlocks, goroutine/timer/listener leaks, nil dereferences, R8/ProGuard stripping, frontend↔backend URL/field mismatches, broken error handling, silent data loss.
3. **P2 Unfinished / Stubbed / Partially Wired Features**:
   - `TODO` / `FIXME` / `stub` / `not implemented` / placeholder handlers, backend endpoints with no UI (or UI calling missing/stubbed endpoints), half-wired features (video gen, object storage, cluster/worker, 2FA, OAuth, support desk, desktop browser/computer-use, Android feature parity).
4. **P3 High-Value Additions & Hardening**:
   - Concrete, implementable improvements with clear scope (automated tests, resilience/retry, observability, missing UX guards, deployment/worker wiring).

## 2. Parallel Subsystem Fan-Out

Split the repository into four independent audit tracks:
- **Track A — Go Backend & Infra** (`server/cmd/`, `server/internal/`, `deploy/`, `Dockerfile`)
- **Track B — Shared UI & Web** (`packages/ui/src/`, `web/src/`, `web/site/`)
- **Track C — Desktop & CLI** (`windows/desktop/`, `cli/`, `scripts/`)
- **Track D — Android Client** (`android/app/src/`)

## 3. Execution & Verification Workflow

1. Run automated static baselines first: `go vet ./...`, `go test ./...`, `npm run i18n:check`, `tsc --noEmit`, `./gradlew :app:testDebugUnitTest`.
2. Aggregate findings from all 4 tracks into a single deduplicated audit report (P0 → P1 → P2 → P3 + concrete list of recommended additions).
3. Fix all P0/P1 bugs and complete high-priority P2 unfinished features cleanly without breaking existing contracts.
4. Before claiming completion or shipping, execute **every applicable gate** in `.agents/skills/verify-before-ship/SKILL.md` (automated tests + headless Chrome visual/console check + Android emulator runtime/screenshot check + production health check).
