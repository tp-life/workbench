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
  - `@workbench/shell` — White-label workbench shell (see below), settings center, multi-device Sync & Backup UI, plugin runtime
- **Showcase (`examples/starter-app`)**: Two-device syncable demo app (`bookmarks` + `pomodoro`).

## Quick Start

```bash
go test ./...
cd examples/starter-app && go test ./...
make build-host
```

## Frontend shell (v0.4)

`@workbench/shell` is one shell for every distribution: the rail and module panel (with the
< 1024 px floating panel and the < 768 px phone layout with bottom navigation), modules mounted on
first visit and kept alive, ⌘K with search sources, the home page (drag, side column, widths,
hidden blocks), the notification center, the settings center (`#settings/<tab>[/<focus>]`), audio
and video docks, plugins and external connectors.

```tsx
import { createWorkbenchApp } from '@workbench/shell'

createWorkbenchApp({
  modules: [bookmarks, pomodoro],      // WorkbenchModuleUI declarations, in rail order
  keyPrefix: 'starter-hub',            // localStorage keys, Web Lock names and window events
  routeAliases: { old: 'bookmarks' },  // merged / renamed modules ("#old/…" opens bookmarks)
  settingsTabs: [], overlays: [], providers: [],
}).mount('#root')
```

- `createWorkbenchApp` brings the kernel defaults; `createWorkbenchHost` is for a distribution that
  configures the shell services itself before anything renders (`configureShellHost`,
  `configureRouting`, `configureShellModules`, `configureShellFrame`, `configureShellHome`,
  `configureShellComponents`, `configureMedia`, `configureMediaDocks`, `configureHostUI`).
- Module metadata (title, subtitle, icon, group, `mergedInto`, `isNew`) lives in a `WorkbenchModuleMeta`
  object the declaration spreads; keep it in its own file so the shell's main chunk does not pull in
  module pages.
- Module contract v2: every `ctx` carries `features`, `search`, `settings` and `route` next to `ui`
  (`openSettings`, `openPalette`), `capabilities`, `slots`, `commands`, `media`, `collection` and
  `blobs`. React code inside the shell may use the matching hooks instead (`useFeatures`,
  `useRegisterShellSearch`, `useSettingsChanged`, `readHash`, `useShellChrome`).
- Slot hosts: `SlotActionBar` / `SlotCardHost` read the shell's broker (wake `onSlot:<slot>`
  plugins) and render plugin and SDK contributions alike; outside a shell pass `ctx`.
- Settings panes (sync, AI, API tokens, module data, capability bus) are exported from
  `@workbench/shell/settings`, so a distribution's main chunk stays small.

### Upgrading from v0.3

- `ShellApp` and the old kernel media player are gone: mount `createWorkbenchApp` (or
  `createWorkbenchHost`).
- `WorkbenchModuleContext.features/search/settings/route` and `ui.openSettings/openPalette` are
  required: code that builds its own context must provide them (or use `createModuleContext`).
- `SlotActionBar` / `SlotCardHost`: `ctx` is optional, `compact` became `iconOnly` (icon buttons).
- Local keys and window events come from `keyPrefix` (`hostKey('_audio_positions')`, …): pass the
  prefix your app used before to keep its stored state.
