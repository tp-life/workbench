/**
 * @workbench/sdk — Unified TypeScript contracts for the Workbench Host Kernel:
 * - Manifest v2 (Capabilities, Typed Action & Shadow DOM Card Slots, Activation Events)
 * - Module Registration & Host Context (ctx.ui, ctx.media, ctx.events, ctx.capabilities, ctx.slots, ctx.collection, ctx.blobs)
 * - Live Capability & Slot Topology Snapshot Types
 * - Sandbox Iframe postMessage Bridge SDK (DashbordEmbed)
 */

import type { ComponentType, ReactNode } from 'react'

export type CleanupFn = () => void
export type Tone = 'ok' | 'warn' | 'error' | 'info' | 'muted' | 'unknown'

export interface BrandPayload {
  app_id: string
  app_name: string
  tagline?: string
  version: string
  session_cookie: string
  storage_prefix: string
  sync_prefix: string
  primary_color?: string
  default_theme: 'system' | 'light' | 'dark'
  logo_svg?: string
  profile: 'desktop' | 'server'
  allow_exec: boolean
  require_auth: boolean
}

export interface RouteTarget {
  module: string
  tab?: string
  ref?: string
}

// ---------------- Live SSE Event Stream Client ----------------

export interface WorkbenchLiveEvent<TPayload = any> {
  seq?: number
  type: string
  source?: string
  summary?: string
  detail?: string
  severity?: string
  link?: RouteTarget
  payload?: TPayload
  at?: string
}

export interface LiveEventClient {
  subscribe(cb: (ev: WorkbenchLiveEvent) => void): CleanupFn
}

// ---------------- Global 3-Track Media Service ----------------

export type MediaChannel = 'main' | 'ambient' | 'sfx'
export type SynthPreset = 'rain' | 'brown' | 'white' | 'waves' | 'chime' | 'focus-tone'

export interface MediaTrack {
  id: string
  src?: string
  /** Optional built-in WebAudio procedural generator ("rain" | "brown" | "white" | "waves" | "focus-tone") so demos & timers work offline. */
  synthPreset?: SynthPreset
  title: string
  subtitle?: string
  artist?: string
  artwork?: string
  sourceRoute?: RouteTarget
  rememberPosition?: boolean
}

export interface MediaServiceApi {
  mainTrack: MediaTrack | null
  mainStatus: 'idle' | 'loading' | 'playing' | 'paused' | 'error'
  ambientTrack: MediaTrack | null
  ambientPlaying: boolean
  ambientVolume: number
  autoDuck: boolean
  ducked: boolean
  volume: number
  playMain(track: MediaTrack, opts?: { startAt?: number }): void
  toggleMain(): void
  pauseMain(): void
  closeMain(): void
  playAmbient(track: MediaTrack): void
  stopAmbient(): void
  setAmbientVolume(v: number): void
  setAutoDuck(enabled: boolean): void
  playSfx(preset?: 'chime' | 'done'): void
  setVolume(v: number): void
}

// ---------------- Host Top-Level UI Delegation (ctx.ui) ----------------

export interface ConfirmOptions {
  title: string
  description: string
  impacts?: string[]
  impactTitle?: string
  extraCheck?: { label: string; riskHint?: string; defaultChecked?: boolean }
  confirmLabel?: string
  tone?: 'primary' | 'danger'
}

export interface ToastActionButton {
  label: string
  onClick: () => void
}

export interface ToastOptions {
  tone?: 'ok' | 'info' | 'warn' | 'error'
  message: string
  detail?: string
  durationMs?: number
  link?: RouteTarget
  actionLabel?: string
  onAction?: () => void
  buttons?: ToastActionButton[]
}

export interface HostUIApi {
  confirm(opts: ConfirmOptions): Promise<{ confirmed: boolean; extraChecked: boolean }>
  openDrawer(opts: {
    title: string
    subtitle?: string
    width?: number
    render: (props: { close: () => void }) => ReactNode
  }): CleanupFn
  toast(opts: ToastOptions): void
  /**
   * Opens a centered modal in the shell's style, rendered at the root (no mount point needed), so a
   * module's UI capability (e.g. `<module>.open_<entity>.v1`) can show its own dialog for any caller.
   * Returns a function that closes it.
   */
  openModal(opts: ModalOptions): CleanupFn
}

export interface ModalOptions {
  title: string
  description?: string
  /** Max width in px (default 560). */
  width?: number
  /** Called once the modal closed (by close(), Escape or the backdrop). */
  onClose?: () => void
  /**
   * v0.5: render() draws its own dialog (e.g. a module's existing modal component); the host only
   * mounts it at the root, without its own frame, title or backdrop.
   */
  chromeless?: boolean
  render: (props: { close: () => void }) => ReactNode
}

// ---------------- Bidirectional Capability & Slot Broker ----------------

export interface ActionSlotContribution<TPayload = any> {
  id: string
  contributorId: string
  target: string
  label: string
  icon?: string
  when?: (payload: TPayload) => boolean
  run: (payload: TPayload, ctx: WorkbenchModuleContext) => void | Promise<void>
}

export interface CardSlotContribution<TPayload = any> {
  id: string
  contributorId: string
  target: string
  title: string
  /** Optional CSS injected into the isolated ShadowRoot alongside inherited --color-* / --radius-* tokens. */
  shadowCss?: string
  when?: (payload: TPayload) => boolean
  mount: (
    shadowRoot: ShadowRoot,
    container: HTMLElement,
    payload: TPayload,
    ctx: WorkbenchModuleContext,
  ) => CleanupFn | void
}

// ---------------- Declarative container slots (v0.5) ----------------
//
// A container module (e.g. an editor) declares the slots it opens and renders whatever enabled
// modules contribute; it never names a contributor. Contributors attach in their setup(ctx).
//
// Slot kinds:
//   action / selection-action — buttons (ActionSlotContribution; the payload is the container's,
//                               e.g. the current selection for selection-action)
//   card                      — ShadowRoot cards (CardSlotContribution)
//   slash-command             — command-menu items that insert content (SlashSlotContribution)
//   block                     — embedded content blocks (BlockSlotContribution)
//   panel                     — React sections rendered inside the container's page (PanelSlotContribution)

export type SlotKind = 'action' | 'card' | 'slash-command' | 'block' | 'selection-action' | 'panel'

export interface DeclaredSlotSpec {
  id: string
  ownerId: string
  kind: SlotKind
  title: string
  description?: string
}

/** What a slash command (or other inserting contribution) may do inside the container. */
export interface CommandInsertContext {
  /** Inserts Markdown at the cursor (the container converts it to its own document model). */
  insertMarkdown: (md: string) => void
  /** Inserts a block of a contributed type (see BlockSlotContribution.dataAttr) with its attributes. */
  insertBlock: (blockType: string, attrs: Record<string, any>) => void
  /** Opens a popover anchored at the cursor (rect is null when the container has no caret). */
  openPopover: (render: (props: { rect: DOMRect | null; close: () => void }) => ReactNode) => void
  /** Opens a modal over the container. */
  openModal: (render: (props: { close: () => void }) => ReactNode, opts?: { title?: string; width?: number }) => void
  rect: DOMRect | null
  /** Container-specific context (e.g. the open document's id and read-only state). */
  meta: Record<string, any>
}

export interface SlashSlotContribution {
  id: string
  contributorId: string
  target: string
  title: string
  hint?: string
  icon?: string | ComponentType<{ className?: string }>
  keywords?: string
  group?: string
  badge?: string
  when?: (meta: Record<string, any>) => boolean
  /**
   * Short label when the container may also offer this command as a toolbar button (containers
   * without a toolbar ignore it). insertCtx.rect is then the button's rect.
   */
  toolbarLabel?: string
  run: (insertCtx: CommandInsertContext, ctx: WorkbenchModuleContext) => void | Promise<void>
}

/** Props of a contributed block renderer. */
export interface BlockRenderProps<TAttrs = Record<string, any>> {
  attrs: TAttrs
  editable: boolean
  meta?: Record<string, any>
  onUpdateAttrs?: (patch: Partial<TAttrs>) => void
  onRemove?: () => void
}

/**
 * A content block a module embeds in a container's documents. The container stores the block as
 * an element carrying `dataAttr` plus its raw attributes, and must keep a block whose contributor
 * is missing or switched off **byte for byte** (raw attributes untouched, shown via fallbackText or
 * a neutral placeholder), so disabling a module never loses content.
 */
export interface BlockSlotContribution<TAttrs = Record<string, any>> {
  id: string
  contributorId: string
  target: string
  /** HTML data attribute marking the block, e.g. "data-chart"; unique per container slot. */
  dataAttr: string
  /** Parses the element's raw string attributes; null rejects the element (it stays raw). */
  parseAttrs: (rawAttrs: Record<string, string>) => TAttrs | null
  /** Serializes the block's attributes back to raw string attributes (inverse of parseAttrs). */
  serializeAttrs: (attrs: TAttrs) => Record<string, string>
  /** Markdown / plain-text form for export, search and previews. */
  serializeMarkdown: (attrs: TAttrs) => string
  render: ComponentType<BlockRenderProps<TAttrs>>
  /** Short text shown when the block cannot render (contributor off, render failed). */
  fallbackText?: (attrs: TAttrs) => string
  /**
   * Optional follow-up offered when the user deletes the block in an editable container, e.g. also
   * deleting the record it references. The container shows the message with these actions next to
   * an undo, and drops the prompt when the block comes back (cut and paste).
   */
  removal?: BlockRemovalPrompt<TAttrs>
}

/** Props of a contributed panel: the container's payload and the contributing module's context. */
export interface PanelRenderProps<TPayload = any> {
  payload: TPayload
  ctx: WorkbenchModuleContext
}

/**
 * A section a module renders inside another module's page (e.g. a project's 日程 panel). Unlike
 * cards it shares the page's DOM and styles; the container wraps each panel in an error boundary
 * and orders them by `order` (then contributor).
 */
export interface PanelSlotContribution<TPayload = any> {
  id: string
  contributorId: string
  target: string
  title: string
  /** Lower first; default 100. */
  order?: number
  when?: (payload: TPayload) => boolean
  render: ComponentType<PanelRenderProps<TPayload>>
}

export interface BlockRemovalPrompt<TAttrs = Record<string, any>> {
  message: string
  actions: {
    label: string
    danger?: boolean
    /** Resolves to a short confirmation for a toast (or nothing); rejecting reports the error. */
    run: (attrs: TAttrs) => Promise<string | void>
  }[]
}

export interface BrokerCapabilityStatus {
  id: string
  title: string
  description?: string
  effect?: string
  visibility?: string
  required_host_cap?: string
  permission_label?: string
  provider_id: string
  available: boolean
  call_count: number
  last_called_at?: string
  last_caller?: string
  consumers: string[]
}

export interface BrokerSlotTopology {
  id: string
  title: string
  kind: string
  description?: string
  owner_id: string
  owner_available: boolean
  contributions: {
    contributor_id: string
    contribution: {
      target: string
      id: string
      label: string
      icon?: string
      kind?: string
    }
  }[]
}

/** A backend aggregation point (v0.5) and its contributors. */
export interface BrokerExtensionPoint {
  id: string
  title: string
  description?: string
  owner_id: string
  owner_available: boolean
  /** False for contributions whose point nobody declared. */
  registered: boolean
  contributors: { id: string; available: boolean }[]
}

export interface BrokerTopologySnapshot {
  capabilities: BrokerCapabilityStatus[]
  slots: BrokerSlotTopology[]
  /** v0.5: backend extension points (absent from older hosts). */
  extensions?: BrokerExtensionPoint[]
  stats: {
    total_capabilities: number
    available_capabilities: number
    total_slots: number
    total_extension_points?: number
    total_calls: number
  }
}

/**
 * Bidirectional Capability Broker client.
 *
 * Cross-module UI Delegation (Level-3) Convention:
 * Modules that expose rich native interactive dialogs/pickers (such as `projects.open_task_editor.v1`)
 * register a frontend capability via `ctx.capabilities.provide('<module>.open_<entity>.v1', handler)`
 * inside `setup(ctx)` and return a Promise resolving to `{ saved: boolean; data?: T }` (or `null` if cancelled).
 * Consumers check `ctx.capabilities.isAvailable(...)` and fall back gracefully when the provider is absent.
 */
export interface CapabilityBrokerClient {
  provide<Req = any, Res = any>(
    capabilityId: string,
    handler: (input: Req, meta: { callerId: string }) => Promise<Res> | Res,
  ): CleanupFn
  isAvailable(capabilityId: string): boolean
  onAvailabilityChange(capabilityId: string, cb: (available: boolean) => void): CleanupFn
  call<Req = any, Res = any>(capabilityId: string, input?: Req, opts?: { timeoutMs?: number }): Promise<Res>
  getTopology(): BrokerTopologySnapshot | null
  refreshTopology(): Promise<BrokerTopologySnapshot | null>
}

export interface CommandRegistryClient {
  /** Dynamically registers commands into the host Command Palette (⌘K) until the returned cleanup is invoked. */
  register(items: CommandSpec[]): CleanupFn
}

export interface SlotRegistryClient {
  contributeAction<TPayload = any>(contribution: ActionSlotContribution<TPayload>): CleanupFn
  getActions<TPayload = any>(targetSlot: string, payload?: TPayload): ActionSlotContribution<TPayload>[]
  contributeCard<TPayload = any>(contribution: CardSlotContribution<TPayload>): CleanupFn
  getCards<TPayload = any>(targetSlot: string, payload?: TPayload): CardSlotContribution<TPayload>[]
  /** v0.5: declares a slot this module owns (its ID must start with the module ID). */
  declareSlot(spec: Omit<DeclaredSlotSpec, 'ownerId'>): CleanupFn
  /** v0.5: the declared spec of a slot, if its owner declared it. */
  getSlot(slotId: string): DeclaredSlotSpec | null
  /** v0.5: adds a slash command to a container's slash-command slot. */
  contributeSlash(contribution: SlashSlotContribution): CleanupFn
  /** v0.5: enabled slash commands of a slot whose `when(meta)` matches; run gets the contributor's ctx. */
  getSlash(targetSlot: string, meta?: Record<string, any>): SlashSlotContribution[]
  /** v0.5: adds a content block type to a container's block slot. */
  contributeBlock<TAttrs = Record<string, any>>(contribution: BlockSlotContribution<TAttrs>): CleanupFn
  /** v0.5: enabled block types of a slot. */
  getBlocks(targetSlot: string): BlockSlotContribution[]
  /** Adds a panel to a panel slot; it renders with the contributing module's context. */
  contributePanel<TPayload = any>(contribution: PanelSlotContribution<TPayload>): CleanupFn
  /** Enabled panels of a panel slot whose `when(payload)` matches, in order. */
  getPanels<TPayload = any>(targetSlot: string, payload?: TPayload): PanelSlotContribution<TPayload>[]
  subscribe(cb: () => void): CleanupFn
}

// ---------------- Tier 2 Structured Sync Collection & Content-Addressed Blobs ----------------

/**
 * One structured record of a module's collection (module_records). The same shape is returned by
 * ctx.collection(), the plugin ctx.db.collection() and the Settings Center data explorer.
 */
export interface CollectionRecord<T = Record<string, any>> {
  id: string
  module_id: string
  collection: string
  data: T
  /** Names of the record's sealed secrets (module UIs can write secrets but never read them back). */
  secrets_set?: string[]
  idx_str_1?: string
  idx_str_2?: string
  idx_num_1?: number
  search_text?: string
  local_only?: boolean
  field_hlcs?: Record<string, string>
  created_at: string
  updated_at: string
}

export interface CollectionWriteOptions {
  idxStr1?: string
  idxStr2?: string
  idxNum1?: number
  searchText?: string
  /** Sealed, write-only values; synced only with the sync_credentials switch on. */
  secrets?: Record<string, string>
}

export interface CollectionClient<T = Record<string, any>> {
  list(filter?: {
    idxStr1?: string
    idxStr2?: string
    num1Min?: number
    num1Max?: number
    q?: string
    orderBy?: 'updated_desc' | 'updated_asc' | 'created_desc' | 'num1_desc' | 'num1_asc' | 'id_asc'
    limit?: number
    offset?: number
  }): Promise<{ items: CollectionRecord<T>[]; total: number }>
  get(recordId: string): Promise<CollectionRecord<T> | null>
  /** Creates or replaces the record. localOnly keeps it on this device (never synced). */
  put(recordId: string, data: T, opts?: CollectionWriteOptions & { localOnly?: boolean }): Promise<CollectionRecord<T>>
  /** Merges top-level fields (null deletes a field); only changed fields advance their sync clocks. */
  patch(
    recordId: string,
    partial: Partial<T>,
    opts?: CollectionWriteOptions & { clearSecrets?: string[] },
  ): Promise<CollectionRecord<T>>
  remove(recordId: string): Promise<boolean>
}

export interface BlobUploadResult {
  sha256: string
  module_id: string
  size: number
  mime: string
  /** Whether a sealed copy reached the sync bucket. */
  synced: boolean
  url: string
}

export interface BlobStoreClient {
  put(data: Blob | ArrayBuffer | Uint8Array, mimeType?: string): Promise<BlobUploadResult>
  url(sha256: string): string
}

// ---------------- Shell services (contract v2) ----------------
//
// Contract v2 (kernel v0.4): the shell services every module context carries. React code in a
// workbench shell may use the matching @workbench/shell hooks instead (useFeatures, useRegisterShellSearch,
// useSettingsChanged, readHash …); ctx is the way for plugins, providers and code outside the React tree.

/** Feature switches of this device (GET /api/features), plus the server-mode exec capability gate. */
export interface FeatureClient {
  /** Whether a module or feature is enabled on this device; unknown IDs count as enabled. */
  enabled(id: string): boolean
  /** Whether the host allows a capability such as 'exec' (server mode turns some off). */
  allows(capability: string): boolean
  subscribe(cb: () => void): CleanupFn
}

/** One ⌘K search hit. `run` defaults to navigating to `link`. */
export interface SearchHit {
  id: string
  /** Group heading in the palette, e.g. "笔记". */
  category: string
  title: string
  sub?: string
  keywords?: string[]
  badge?: string
  icon?: ComponentType<{ className?: string }>
  link?: RouteTarget
  run?: () => void
}

/** Async ⌘K search source, queried once the input has at least 2 characters. */
export type SearchProvider = (query: string, signal: AbortSignal) => Promise<SearchHit[]>

export interface SearchRegistryClient {
  register(provider: SearchProvider): CleanupFn
}

/** Cross-module "settings changed" bus (a module saved settings another module reads). */
export interface SettingsBusClient {
  onChanged(cb: (scope: string) => void): CleanupFn
  emitChanged(scope: string): void
}

export interface RouteClient {
  /** The current route of the shell (module, tab and ref from the address). */
  current(): RouteTarget
  subscribe(cb: (route: RouteTarget) => void): CleanupFn
}

/** Shell UI actions added in contract v2 on top of HostUIApi. */
export interface ShellUIExtras {
  /** Opens the settings center on a tab: a shell tab ID, `module:<id>` or `ext:<id>`. */
  openSettings(tab?: string, focus?: string): void
  /** Opens the ⌘K palette. */
  openPalette(): void
}

/** The services a v2 shell hands to every module (see WorkbenchModuleContext). */
export interface ShellServices {
  ui: HostUIApi & ShellUIExtras
  features: FeatureClient
  search: SearchRegistryClient
  settings: SettingsBusClient
  route: RouteClient
}

export interface WorkbenchModuleContext {
  readonly moduleId: string
  readonly brand: BrandPayload
  readonly theme: 'light' | 'dark'
  readonly ui: HostUIApi & ShellUIExtras
  readonly media: MediaServiceApi
  readonly events: LiveEventClient
  readonly capabilities: CapabilityBrokerClient
  readonly slots: SlotRegistryClient
  readonly commands: CommandRegistryClient
  readonly blobs: BlobStoreClient
  /** Contract v2: feature switches and capability gates. */
  readonly features: FeatureClient
  /** Contract v2: ⌘K search sources. */
  readonly search: SearchRegistryClient
  /** Contract v2: cross-module settings bus. */
  readonly settings: SettingsBusClient
  /** Contract v2: the current route. */
  readonly route: RouteClient
  navigate(target: RouteTarget): void
  collection<T = Record<string, any>>(name: string): CollectionClient<T>
  apiFetch<T = any>(path: string, init?: RequestInit): Promise<T>
}

// ---------------- Declarative Module UI Registration ----------------

export interface NavItemSpec {
  id: string
  label: string
  badge?: string | number
}

export interface CommandSpec {
  id: string
  title: string
  sub?: string
  run: (ctx: WorkbenchModuleContext) => void
}

export interface WorkbenchPageProps {
  ctx: WorkbenchModuleContext
  activeTab: string
  activeRef?: string
  /** True while this module page is currently visible; false while kept alive in the background. */
  active?: boolean
  onSelectTab: (tab: string) => void
  onClearRef?: () => void
}

/** A module's rail / palette metadata: what a host needs to list it without loading its code. */
export type WorkbenchModuleMeta = Pick<WorkbenchModuleUI, 'id' | 'title' | 'subtitle' | 'icon' | 'iconComponent' | 'group' | 'isNew' | 'mergedInto' | 'color'>

export type DeclarationMode = 'off' | 'warn' | 'enforce'

export interface FrontendCapabilitySpec {
  id: string
  title: string
  description?: string
}

export interface FrontendConsumedCapability {
  id: string
  optional?: boolean
  /** Whether this capability is provided by a frontend module or the backend broker. */
  layer?: 'frontend' | 'backend'
  degradation?: string
}

export interface FrontendSlotContributionSpec {
  id: string
  target: string
  kind: SlotKind
  title: string
  description?: string
}

export interface FrontendHostServiceRequirement {
  name: 'media' | 'blobs' | 'commands' | 'search' | 'events'
  optional?: boolean
  note?: string
}

/**
 * Pure-metadata frontend declaration of a module (zero React/heavy imports): what capabilities and
 * slots it provides, consumes and contributes to. Registered eagerly by the shell for settings UI
 * topology and optional strict declaration gates without affecting lazy page code-splitting.
 */
export interface ModuleFrontendManifest {
  id: string
  provides?: FrontendCapabilitySpec[]
  consumes?: FrontendConsumedCapability[]
  slots?: Omit<DeclaredSlotSpec, 'ownerId'>[]
  contributes?: FrontendSlotContributionSpec[]
  hostServices?: FrontendHostServiceRequirement[]
}

export interface WorkbenchModuleUI {
  id: string
  title: string
  subtitle?: string
  icon?: string
  /** Optional custom React icon component for the primary rail (takes precedence over icon string lookup). */
  iconComponent?: ComponentType<{ size?: number }>
  group?: string
  /** When true, Page renders full-bleed inside the shell stage (e.g. using ModuleSidebarLayout with its own stateful secondary sidebar). */
  fullBleed?: boolean
  /** Optional lazy activation triggers (defaults to onPage:<id>). */
  activationEvents?: string[]
  navItems?: NavItemSpec[]
  commands?: CommandSpec[]
  /** Optional pure-metadata frontend declaration (provides, consumes, slots, contributes). */
  manifest?: ModuleFrontendManifest
  /** Called once when the module is activated to register capabilities, background reminder listeners, or cross-module slot actions. */
  setup?: (ctx: WorkbenchModuleContext) => CleanupFn | void
  Page?: ComponentType<WorkbenchPageProps>
  /** Optional code-split page loader; mounted lazily on first visit and kept alive across route switches. */
  lazyPage?: () => Promise<{ default: ComponentType<WorkbenchPageProps> }>
  SettingsPane?: ComponentType<{ ctx: WorkbenchModuleContext }>
  /** @deprecated Contract v1; use `homeBlocks`, which carries the layout defaults. */
  HomeWidgets?: Record<string, ComponentType<{ ctx: WorkbenchModuleContext; span: number }>>
  // ---- Contract v2 (kernel v0.4): metadata the flagship kept in its own module tables ----
  /** Another module that hosts this one (its page opens inside that module, e.g. deploy → projects). */
  mergedInto?: string
  /** Shows a "new" marker in the sidebar. */
  isNew?: boolean
  /** Accent color of the module tile (CSS color), used by connector-style modules. */
  color?: string
  /** Home blocks this module contributes; block IDs must match the backend's home layout IDs. */
  homeBlocks?: HomeBlockSpec[]
  /** ⌘K search sources registered while the module is enabled (it need not be visited first). */
  searchProviders?: SearchProvider[]
}

/** Column span of a home block on the 12-column home grid. */
export type HomeBlockSpan = 3 | 4 | 6 | 8 | 12

export interface HomeBlockProps {
  ctx: WorkbenchModuleContext
  span: HomeBlockSpan
  /** True while the home page is visible. */
  active: boolean
  /** True while the home layout is being edited. */
  editing: boolean
}

/** A home block declared by a module (WorkbenchModuleUI.homeBlocks) or by a distribution. */
export interface HomeBlockSpec {
  /** Layout ID; must equal the ID the backend registers in its default home order. */
  id: string
  title: string
  icon?: ComponentType<{ className?: string }>
  defaultSpan?: HomeBlockSpan
  /** Starts in the side column. */
  side?: boolean
  /** Feature ID gating the block; defaults to the owning module. */
  feature?: string
  /** Sort priority when the backend sends no order (lower first). */
  priority?: number
  Component?: ComponentType<HomeBlockProps>
  lazyComponent?: () => Promise<{ default: ComponentType<HomeBlockProps> }>
}

// ---------------- Sandbox Iframe postMessage Bridge SDK ----------------

export interface EmbedBridgeConnection {
  getTheme(): 'light' | 'dark'
  onThemeChange(cb: (theme: 'light' | 'dark') => void): CleanupFn
  notify(title: string, detail?: string): void
  callCapability<Req = any, Res = any>(capabilityId: string, input: Req, opts?: { timeoutMs?: number }): Promise<Res>
  destroy(): void
}

function isSafeCssVarName(name: string): boolean {
  return /^--[a-zA-Z0-9_-]{1,64}$/.test(name)
}

function isSafeCssVarValue(val: unknown): val is string {
  if (typeof val !== 'string') return false
  const trimmed = val.trim()
  return Boolean(trimmed && trimmed.length <= 256 && !/[;{}<>\\]/.test(trimmed))
}

export function connectEmbedBridge(targetOrigin = '*'): Promise<EmbedBridgeConnection> {
  return new Promise((resolve) => {
    let currentTheme: 'light' | 'dark' = 'light'
    const listeners = new Set<(t: 'light' | 'dark') => void>()
    const pending = new Map<string, { resolve: (v: any) => void; reject: (e: Error) => void; timer: ReturnType<typeof setTimeout> }>()
    let nonce = ''
    let activeNs: 'dashbord-embed-v1' | 'workbench-embed-v1' = 'workbench-embed-v1'

    const applyTokens = (tokens: unknown) => {
      if (!tokens || typeof tokens !== 'object' || typeof document === 'undefined') return
      for (const [k, v] of Object.entries(tokens as Record<string, unknown>)) {
        if (isSafeCssVarName(k) && isSafeCssVarValue(v)) {
          document.documentElement.style.setProperty(k, v.trim())
        }
      }
    }

    const onMessage = (ev: MessageEvent) => {
      if (!ev || typeof window === 'undefined' || ev.source !== window.parent) return
      const msg = ev.data
      if (!msg || typeof msg !== 'object') return
      if (msg.ns !== 'workbench-embed-v1' && msg.ns !== 'dashbord-embed-v1') return

      if (msg.type === 'init') {
        const incomingNonce = String(msg.channelNonce || msg.nonce || '')
        if (!incomingNonce) return
        if (nonce && incomingNonce !== nonce) return
        nonce = incomingNonce
        activeNs = msg.ns
        currentTheme = msg.theme === 'dark' ? 'dark' : 'light'
        if (typeof document !== 'undefined') {
          document.documentElement.dataset.theme = currentTheme
        }
        applyTokens(msg.cssVars || msg.tokens)
        resolve(conn)
        return
      }

      const msgNonce = String(msg.channelNonce || msg.nonce || '')
      if (!nonce || msgNonce !== nonce) return

      if (msg.type === 'theme') {
        currentTheme = msg.theme === 'dark' ? 'dark' : 'light'
        if (typeof document !== 'undefined') {
          document.documentElement.dataset.theme = currentTheme
        }
        applyTokens(msg.cssVars || msg.tokens)
        listeners.forEach((fn) => {
          try {
            fn(currentTheme)
          } catch {
            // isolate listener errors
          }
        })
      } else if ((msg.type === 'rpc-result' || msg.type === 'rpc-reply') && msg.reqId) {
        const req = pending.get(msg.reqId)
        if (req) {
          pending.delete(msg.reqId)
          clearTimeout(req.timer)
          if (msg.ok === false || msg.error) req.reject(new Error(String(msg.error || 'Host RPC error')))
          else req.resolve(msg.result)
        }
      }
    }

    window.addEventListener('message', onMessage)

    const conn: EmbedBridgeConnection = {
      getTheme: () => currentTheme,
      onThemeChange: (cb) => {
        listeners.add(cb)
        return () => listeners.delete(cb)
      },
      notify: (title, detail) => {
        if (!nonce || !window.parent || window.parent === window) return
        if (activeNs === 'dashbord-embed-v1') {
          window.parent.postMessage(
            { ns: activeNs, channelNonce: nonce, type: 'rpc', reqId: Math.random().toString(36).slice(2), method: 'notify', params: { title, detail } },
            targetOrigin,
          )
        } else {
          window.parent.postMessage({ ns: activeNs, nonce, type: 'notify', title, detail }, targetOrigin)
        }
      },
      callCapability: (capabilityId, input, opts) => {
        if (!nonce || !window.parent || window.parent === window) {
          return Promise.reject(new Error('Embed bridge not initialized'))
        }
        const reqId = typeof crypto !== 'undefined' && typeof crypto.randomUUID === 'function' ? crypto.randomUUID() : Math.random().toString(36).slice(2)
        const waitMs = opts?.timeoutMs && opts.timeoutMs > 0 ? opts.timeoutMs : 15000
        return new Promise((res, rej) => {
          const timer = setTimeout(() => {
            if (!pending.has(reqId)) return
            pending.delete(reqId)
            rej(new Error(`Embed capability call timeout: ${capabilityId}`))
          }, waitMs)
          pending.set(reqId, { resolve: res, reject: rej, timer })
          if (activeNs === 'dashbord-embed-v1') {
            window.parent.postMessage(
              { ns: activeNs, channelNonce: nonce, type: 'rpc', reqId, method: 'capabilities.call', params: { capability: capabilityId, input, timeoutMs: opts?.timeoutMs } },
              targetOrigin,
            )
          } else {
            window.parent.postMessage(
              { ns: activeNs, nonce, type: 'call-cap', reqId, capabilityId, input },
              targetOrigin,
            )
          }
        })
      },
      destroy: () => {
        window.removeEventListener('message', onMessage)
        pending.forEach((p) => {
          clearTimeout(p.timer)
          p.reject(new Error('Embed bridge destroyed'))
        })
        pending.clear()
        listeners.clear()
      },
    }

    if (window.parent && window.parent !== window) {
      window.parent.postMessage({ ns: 'workbench-embed-v1', type: 'ready' }, targetOrigin)
      window.parent.postMessage({ ns: 'dashbord-embed-v1', type: 'hello', sdkVersion: '1.0.0' }, targetOrigin)
    }
  })
}

// ---------------- HTTP errors (contract v2) ----------------

/** Error thrown by the shell's API client for a non-2xx response (or a timeout). */
export class ApiError extends Error {
  status: number
  /** Machine-readable reason sent by some endpoints. */
  code?: string
  /** True when the request was aborted by its timeout. */
  timeout?: boolean
  data?: any
  constructor(message: string, status = 0, data?: any) {
    super(message)
    this.name = 'ApiError'
    this.status = status
    this.data = data
    this.code = data && typeof data === 'object' ? data.code : undefined
  }
}
