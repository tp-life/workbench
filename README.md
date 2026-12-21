# Workbench Host Kernel

Zero-business-coupling, white-label Go + React/Tailwind host kernel for building single-binary personal and team workbench applications.

## Included

- **Go Kernel (`github.com/tp-life/workbench`)**:
  - `App` lifecycle, white-label `BrandConfig`, directory flock (`datadir`), AES-256-GCM sealing (`crypto`)
  - Pure-Go SQLite store + module-scoped migrations + Tier 2 structured collections (`store`, `moduledata`)
  - Multi-device E2EE sync & backup engine (`syncer`, `objstore`, `synctest`)
  - Async event bus + delivery log + SSE stream (`events`)
  - Declarative home layout & catalog engine (`workspace`)
  - Permissioned cross-module Capability & Slot Broker (`broker`, `extensions`)
  - HTTP shell with DNS-rebinding/CSRF guards, trusted proxies, login rate limiter, idempotency middleware (`core`, `httpx`)
  - Blank Host binary (`cmd/workbench-host`) with embedded SPA (`webui/dist`, < 250 KiB gzipped)
- **Frontend Kernel Packages (`packages/`)**:
  - `@workbench/sdk` — TypeScript contracts (`WorkbenchModuleUI`, `WorkbenchModuleContext`, capabilities, slots, events)
  - `@workbench/ui` — Shared UI kit, motion hooks, and Tailwind v4 design tokens (`styles.css`)
  - `@workbench/shell` — White-label shell, unified settings + generic multi-device Sync & Backup UI
- **Showcase (`examples/starter-app`)**: Two-device syncable demo app (`bookmarks` + `pomodoro`).

## Quick Start

```bash
go test ./...
cd examples/starter-app && go test ./...
make build-host
```
