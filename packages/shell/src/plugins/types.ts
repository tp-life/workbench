/*
 * Dashbord plugin SDK types (插件系统架构设计方案 §6.2 & 通用宿主框架与模块能力总线方案 §4–§5).
 * sdk/dashbord-plugin-sdk.d.ts is generated from the plugin-facing part of this file
 * (scripts/gen-plugin-sdk.sh); keep the two in sync.
 */

export type CleanupFn = () => void

export interface MountProps<T = Record<string, unknown>> {
  /** Defaults to a container inside an open ShadowRoot created by the host; a Light DOM element when manifest.shadow_dom === false. */
  container: HTMLElement
  ctx: DashbordPluginContext
  theme: 'light' | 'dark'
  data?: T
}

export interface PageNavItem {
  id: string
  label: string
  /** lucide icon name in kebab-case (e.g. "headphones"); unknown names fall back to a puzzle piece. */
  icon?: string
  badge?: number
  section?: string
}

export interface NoteSnapshotPayload {
  card?: {
    title: string
    subtitle?: string
    badge?: string
    cover?: string
    url?: string
    metrics?: { label: string; value: string; tone?: 'ok' | 'warn' | 'error' | 'muted' }[]
    summary?: string
    /** Numbers only: the host draws a theme-aware SVG (raw svg strings are never accepted). */
    sparkline?: { points: number[]; tone?: 'ok' | 'warn' | 'error' | 'info' }
    updatedAt?: string
  }
  /** Optional static HTML; sanitized with a strict allowlist when published. */
  html?: string
}

export interface NoteRefItem {
  id: string
  title: string
  subtitle?: string
  data?: unknown
}

export interface NoteRefHandler {
  search: (query: string) => Promise<NoteRefItem[]>
  toMarkdown?: (item: { id: string; title: string; data?: unknown }) => Promise<string> | string
  mount?: (props: MountProps<{ ref: string; snapshot?: NoteSnapshotPayload }>) => CleanupFn | void
  renderSnapshot?: (ref: string) => Promise<NoteSnapshotPayload>
  onChipClick?: (ref: string) => void
}

export interface PluginCommand {
  id: string
  title: string
  sub?: string
  run: () => void
}

export interface DockBadge {
  text?: string
  pulse?: boolean
  tone?: 'ok' | 'info' | 'warn' | 'error'
}

export interface FetchInit {
  method?: string
  headers?: Record<string, string>
  body?: string
  /** Set when body is base64 (binary uploads). */
  bodyBase64?: boolean
  responseType?: 'text' | 'json' | 'base64'
  timeoutMs?: number
}

export interface NetFetchInit extends RequestInit {
  /** Time to wait for response headers (ms, default 30 000, max 60 000). The body is not limited; abort with `signal`. */
  timeoutMs?: number
}

export interface FetchResult {
  status: number
  headers: Record<string, string>
  body: any
  url: string
}

export interface StorageChange {
  keys: string[]
  source: 'local' | 'sync'
}

// ---------------- Top-level Host UI Delegation (ctx.ui) ----------------

export interface PluginConfirmOptions {
  title: string
  description: string
  impacts?: string[]
  impactTitle?: string
  extraCheck?: {
    label: string
    hint?: string
    riskHint?: string
    defaultChecked?: boolean
    danger?: boolean
  }
  confirmLabel?: string
  tone?: 'primary' | 'danger'
}

export interface PluginConfirmResult {
  confirmed: boolean
  extraChecked: boolean
}

export interface PluginToastOptions {
  message: string
  tone?: 'ok' | 'info' | 'warn' | 'error'
  tab?: string
  ref?: string
  actionLabel?: string
  duration?: number
}

export interface PluginDrawerOptions {
  title: string
  subtitle?: string
  /** Drawer width in px (clamped between 320 and 720; defaults to 440). */
  width?: number
  onClose?: () => void
  /** Mounted in a top-level host drawer (with open ShadowRoot isolation when manifest.shadow_dom !== false). */
  mount: (props: MountProps<{ close: () => void }>) => CleanupFn | void
}

export interface PluginHostUIApi {
  /** Opens a top-level host confirmation dialog and resolves whether the user confirmed. */
  confirm(opts: PluginConfirmOptions): Promise<PluginConfirmResult>
  /** Opens a root-level right slide-over drawer escaping widget/page overflow clipping; returns a close function. */
  openDrawer(opts: PluginDrawerOptions): CleanupFn
  /** Pushes an ephemeral corner toast into the host's unified toast stack. */
  toast(opts: string | PluginToastOptions): void
}

// ---------------- Global 3-Track Media Service (ctx.media) ----------------

export type PluginSynthPreset = 'rain' | 'brown' | 'white' | 'waves' | 'focus-tone'
export type PluginSfxPreset = 'chime' | 'done'

export interface PluginMediaTrack {
  id: string
  /** Audio stream URL (e.g. ctx.asset('assets/rain.mp3') or remote podcast URL). */
  src?: string
  /** Built-in zero-asset WebAudio procedural soundscape ("rain" | "brown" | "white" | "waves" | "focus-tone"). */
  synthPreset?: PluginSynthPreset
  title: string
  subtitle?: string
  author?: string
  image?: string
  articleUrl?: string
  /** Optional target view inside this plugin opened when the user clicks the floating player title. */
  tab?: string
  ref?: string
  rememberPosition?: boolean
}

export interface PluginMediaState {
  mainTrack: PluginMediaTrack | null
  mainStatus: 'idle' | 'loading' | 'playing' | 'paused' | 'error'
  ambientTrack: PluginMediaTrack | null
  ambientPlaying: boolean
  ambientVolume: number
  autoDuck: boolean
  /** True while ambient soundscape is smoothly ducked to 28% gain due to active foreground voice/podcast playback. */
  ducked: boolean
  volume: number
  muted: boolean
}

export interface PluginMediaApi {
  /** Plays a foreground stream on Channel 1 (`main`), pausing competing foreground streams across tabs. */
  playMain(track: PluginMediaTrack, opts?: { fromStart?: boolean; startAt?: number }): void
  toggleMain(): void
  pauseMain(): void
  closeMain(): void
  /** Plays a looping white-noise / soundscape on Channel 2 (`ambient`), auto-ducking to 28% when main/narrator speaks. */
  playAmbient(track: PluginMediaTrack): void
  toggleAmbient(): void
  stopAmbient(): void
  setAmbientVolume(volume: number): void
  setAutoDuck(enabled: boolean): void
  /** Plays a transient cue on Channel 3 (`sfx`) without interrupting `main` or `ambient`. */
  playSfx(input?: PluginSfxPreset | { src?: string; preset?: PluginSfxPreset }): void
  getState(): PluginMediaState
  onChange(cb: (state: PluginMediaState) => void): CleanupFn
}

// ---------------- Bidirectional Capability & Slot Broker (ctx.capabilities & ctx.slots) ----------------

export interface PluginCapabilityCallOptions {
  timeoutMs?: number
  signal?: AbortSignal
}

export interface BuiltinCollectQuickSaveInput {
  kind?: 'link' | 'text' | 'video' | 'audio' | 'file'
  title?: string
  url?: string
  content?: string
  content_html?: string
  note?: string
  source?: string
  source_label?: string
  meta?: Record<string, unknown>
  file_sha256?: string
  pinned?: boolean
  tags?: string[]
  tag_ids?: string[]
  /** Collect an RSS article (deterministic cross-device sync source + body snapshot) or passage (`excerpt`). */
  rss_article_id?: string
  excerpt?: string
  /** Capture & persist readable HTML snapshot (or supply pre-extracted `snapshot_html` / `extracted_html` / `page_html`). */
  snapshot?: boolean
  snapshot_html?: string
  extracted_html?: string
  page_html?: string
  fetch_meta?: boolean
  allow_dup?: boolean
  remove_later?: boolean
}

export interface BuiltinCollectQuickSaveResult {
  item: Record<string, unknown> & { id: string; title: string; has_snapshot?: boolean }
  existed: boolean
  duplicates?: Record<string, unknown>[]
  snapshot_error?: string
}

export interface BuiltinCollectLookupInput {
  sources?: string[]
  rss_article_ids?: string[]
  url?: string
}

export interface BuiltinCollectLookupResult {
  found: Record<string, string>
  rss_found?: Record<string, string>
  url_items?: Record<string, unknown>[]
}

export interface BuiltinNoteCreateInput {
  id?: string
  parent_id?: string
  title: string
  markdown?: string
  html?: string
  source_url?: string
  overwrite?: boolean
  source?: string
}

export interface BuiltinNoteAppendInput {
  note_id: string
  markdown?: string
  html?: string
  source_url?: string
}

export interface BuiltinNoteDailyAppendInput {
  /** YYYY-MM-DD in local time; defaults to server local today. */
  date?: string
  /** HH:MM in local time; defaults to server local now. */
  time?: string
  title?: string
  url?: string
  site?: string
  quote?: string
  quote_html?: string
  note?: string
  markdown?: string
}

export interface BuiltinNoteDailyAppendResult {
  date: string
  exists: boolean
  note_id: string
  title: string
  folder_title: string
}

export interface BuiltinRSSArticleMarkdownInput {
  article_id: string
  version?: 'original' | 'translation' | 'rewrite'
}

export interface BuiltinRSSArticleMarkdownResult {
  id: string
  title: string
  url: string
  feed_title: string
  version: string
  markdown: string
}

export interface BuiltinCollectSearchInput {
  query?: string
  kind?: 'link' | 'text' | 'video' | 'audio' | 'file'
  tag_id?: string
  tag_name?: string
  source?: string
  site?: string
  archived?: '' | 'only' | 'all'
  pinned?: boolean
  sort?: 'created' | 'updated' | 'title'
  cursor?: string
  limit?: number
  include_tags?: boolean
}

export interface BuiltinNoteSearchInput {
  query?: string
  parent_id?: string
  tag?: string
}

export interface BuiltinScheduleListTodosInput {
  view?: 'inbox' | 'today' | 'upcoming' | 'overdue' | 'all'
  list_id?: string
  project_id?: string
  goal_id?: string
  tag?: string
  q?: string
  include_done?: boolean
  priority?: number
  include_counts?: boolean
}

export interface BuiltinScheduleCreateTodoInput {
  title: string
  description?: string
  list_id?: string
  project_id?: string
  priority?: number
  due_at?: string
  all_day?: boolean
  tags?: string[]
  remind_minutes?: number
  repeat?: string
}

export interface BuiltinProjectsListTasksInput {
  project_id?: string
  status?: 'open' | 'done' | 'all'
  milestone_id?: string
  priority?: number
  overdue?: boolean
  q?: string
  include_archived?: boolean
}

export interface BuiltinProjectsCreateTaskInput {
  project_id: string
  milestone_id?: string
  title: string
  description?: string
  status?: 'todo' | 'doing' | 'done'
  priority?: number
  due_at?: string
  all_day?: boolean
}

export interface BuiltinHotClustersInput {
  category?: 'tech' | 'general'
  rising?: boolean
  matched?: boolean
  unseen?: boolean
  limit?: number
}

export interface BuiltinBooksExportAnnotationsInput {
  book_id: string
  colors?: string[]
}

export interface BuiltinAssetsSearchInput {
  q?: string
  kind?: 'image' | 'video' | 'audio' | 'file'
  source_id?: string
  prefix?: string
  tag_ids?: string[]
  collection_id?: string
  license?: string
  favorite?: boolean
  sort?: string
  limit?: number
  offset?: number
}

export interface BuiltinPracticeCreateCardInput {
  deck_id?: string
  kind?: 'qa' | 'cloze' | 'concept'
  front: string
  back?: string
  tags?: string[]
  source_kind?: string
  source_id?: string
  source_url?: string
}

export interface BuiltinGitHubStarsSearchInput {
  query?: string
  language?: string
  tag?: string
  watched_only?: boolean
  limit?: number
}

export interface PluginCapabilitiesApi {
  /** Exports a capability (`<plugin_id>.<action>.v<N>`) declared under `provides.capabilities` in manifest.json. */
  provide<Req = unknown, Res = unknown>(
    capabilityId: string,
    handler: (input: Req, meta: { callerId: string; signal: AbortSignal }) => Promise<Res> | Res,
  ): CleanupFn
  /** Checks whether a target capability is currently registered and its provider module is enabled. */
  isAvailable(capabilityId: string): boolean
  /** Subscribes to availability changes of `capabilityId` (e.g. when a user toggles a feature module). */
  onAvailabilityChange(capabilityId: string, cb: (available: boolean) => void): CleanupFn
  /** Invokes a cross-module capability (requires `"cap:<capabilityId>"` in manifest permissions for backend capabilities). */
  call<Res = unknown, Req = unknown>(
    capabilityId: string,
    input?: Req,
    opts?: PluginCapabilityCallOptions,
  ): Promise<Res>
}

export interface PluginActionSlotContribution<TPayload = Record<string, unknown>> {
  /** Target host slot ID, e.g. `"rss.article.actions"`, `"collect.item.actions"`, `"notes.toolbar.actions"`. */
  target: string
  id: string
  label: string
  title?: string
  icon?: string
  when?: (payload: TPayload) => boolean
  run: (payload: TPayload) => void | Promise<void>
}

export interface PluginCardSlotContribution<TPayload = Record<string, unknown>> {
  /** Target Level 2 card slot ID, e.g. `"rss.article.inspector"`. */
  target: string
  id: string
  title: string
  when?: (payload: TPayload) => boolean
  mount: (props: MountProps<TPayload>) => CleanupFn | void
}

export interface PluginSlotsApi {
  /** Injects a native DESIGN.md-styled button into a target action slot without exposing raw toolbar DOM. */
  contributeAction<TPayload = Record<string, unknown>>(item: PluginActionSlotContribution<TPayload>): CleanupFn
  /** Injects a ShadowRoot-isolated card into a target inspector/sidebar card slot. */
  contributeCard<TPayload = Record<string, unknown>>(item: PluginCardSlotContribution<TPayload>): CleanupFn
}

// ---------------- Tier 2 Structured Synced Collections & Blobs (ctx.db & ctx.blobs) ----------------

export interface PluginRecord<T = Record<string, unknown>> {
  id: string
  module_id: string
  collection: string
  data: T
  secrets?: Record<string, string>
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

export interface PluginRecordPutOptions {
  secrets?: Record<string, string>
  idxStr1?: string
  idxStr2?: string
  idxNum1?: number
  searchText?: string
  localOnly?: boolean
}

export interface PluginRecordPatchOptions {
  secrets?: Record<string, string>
  clearSecrets?: string[]
  idxStr1?: string
  idxStr2?: string
  idxNum1?: number
  searchText?: string
}

export interface PluginRecordQuery {
  idxStr1?: string
  idxStr2?: string
  num1Min?: number
  num1Max?: number
  q?: string
  orderBy?: 'updated_desc' | 'updated_asc' | 'created_desc' | 'num1_desc' | 'num1_asc' | 'id_asc'
  limit?: number
  offset?: number
}

export interface PluginRecordChangeEvent {
  collection: string
  keys: string[]
  source: 'local' | 'sync'
}

export interface PluginCollection<T = Record<string, unknown>> {
  get(id: string): Promise<PluginRecord<T> | null>
  put(id: string, data: T, opts?: PluginRecordPutOptions): Promise<PluginRecord<T>>
  patch(id: string, partial: Partial<T>, opts?: PluginRecordPatchOptions): Promise<PluginRecord<T>>
  delete(id: string): Promise<boolean>
  query(filter?: PluginRecordQuery): Promise<{ items: PluginRecord<T>[]; total: number }>
  onChange(cb: (ev: PluginRecordChangeEvent) => void): CleanupFn
}

export interface PluginDBApi {
  /** Opens a Tier 2 multi-device field-level HLC synced collection (requires `"collections"` permission). */
  collection<T = Record<string, unknown>>(name: string): PluginCollection<T>
}

export interface PluginBlobMeta {
  sha256: string
  module_id: string
  size: number
  mime: string
  synced: boolean
  created_at: string
}

export interface PluginBlobsApi {
  /** Stores a content-addressed blob locally (and encrypted to R2 when sync is active), returning its SHA-256 metadata. */
  put(data: Blob | ArrayBuffer | Uint8Array | string, opts?: { mime?: string; sync?: boolean }): Promise<PluginBlobMeta>
  /** Fetches a content-addressed blob (auto-pulling from encrypted R2 on cache miss). */
  get(sha256: string): Promise<Response>
  /** Returns a same-origin URL for `<img src>` / `<audio src>` inside the panel. */
  url(sha256: string): string
  /** Checks whether `sha256` exists locally (or on remote sync bucket when `checkRemote` is true). */
  has(sha256: string, opts?: { checkRemote?: boolean }): Promise<boolean>
  /** Deletes the local cached copy of `sha256`. */
  delete(sha256: string): Promise<void>
}

/** Health of a dynamic external connector's upstream program. */
export interface ConnectorStatusInfo {
  state: 'ok' | 'error' | 'unknown' | 'disabled'
  message?: string
  version?: string
  checked_at?: string
}

export interface ConnectorRuntimeInfo {
  mode: 'external' | 'service'
  state: 'running' | 'stopped' | 'failed' | 'not_installed' | 'unknown'
  services?: { kind: string; scope: string; ref: string; name: string; state: string; message?: string }[]
}

/**
 * ctx.connector — only for dynamic external connectors:
 * the UI's channel to its own external program, proxied same-origin with credentials injected by
 * the host (the browser never sees them).
 */
export interface ConnectorChannel {
  /** fetch() to the program's API through /api/x/<id>/<path> (JSON, FormData, SSE, streamed responses). */
  fetch(path: string, init?: RequestInit): Promise<Response>
  /**
   * WebSocket URL for the program's API path, tunnelled through /api/x/<id>/<path> with the
   * credentials injected by the host: `new WebSocket(ctx.connector.wsUrl('events'))`.
   */
  wsUrl(path: string): string
  getStatus(): ConnectorStatusInfo
  onStatusChange(cb: (status: ConnectorStatusInfo) => void): CleanupFn
  /** Runtime of the service bound on this device (mode "external" when none is bound). */
  getRuntime(): Promise<ConnectorRuntimeInfo>
  /** Start / stop / restart the service bound on this device (rejects when none is bound). */
  controlService(action: 'start' | 'stop' | 'restart'): Promise<ConnectorRuntimeInfo>
  /** Opens the extension center on this connector. */
  openSettings(): void
}

export interface DashbordPluginContext {
  readonly pluginId: string
  /** Present only for dynamic external connectors. */
  connector?: ConnectorChannel
  readonly version: string
  /** Base URL of the plugin's package files ("/plugins/<id>/<version>/"). */
  readonly assetBaseUrl: string
  /** Resolves a package-relative path ("assets/rain.mp3") to a URL (cache-busted in dev mode). */
  asset(path: string): string

  // UI extension points
  registerPage(mount: (props: MountProps<{ tab?: string; ref?: string }>) => CleanupFn | void): void
  /** Optional: put the plugin page's views into the Dashbord secondary sidebar and breadcrumb. */
  setPageNav(items: PageNavItem[], activeId: string, onSelect: (id: string) => void): void
  registerWidget(widgetId: string, mount: (props: MountProps<{ span: number; inSide: boolean }>) => CleanupFn | void): void
  /**
   * The panel mounts once and stays mounted while collapsed (persistent). `data` is live: width
   * and collapsed are updated in place, and the container dispatches "db-data-change" (detail =
   * the new values) when either changes, without remounting.
   */
  registerRightDock(mount: (props: MountProps<{ width: number; collapsed: boolean }>) => CleanupFn | void): void
  registerSettings(mount: (props: MountProps) => CleanupFn | void): void
  registerNoteReference(kind: string, handler: NoteRefHandler): void
  registerCommands(items: PluginCommand[]): void
  setRightDockBadge(badge: DockBadge | null): void

  // Top-level host UI delegation, global 3-track media bus & bidirectional capability/slot broker
  ui: PluginHostUIApi
  media: PluginMediaApi
  capabilities: PluginCapabilitiesApi
  slots: PluginSlotsApi

  // Theme, routing and multi-tab cooperation
  getTheme(): 'light' | 'dark'
  onThemeChange(cb: (theme: 'light' | 'dark') => void): CleanupFn
  navigate(target: { module?: string; tab?: string; ref?: string }): void
  /** Exactly one open tab of this browser is the leader (Web Locks). */
  isLeaderTab(): boolean
  /** Runs fn in a single tab only; the signal aborts when the returned cleanup runs or the tab closes. */
  runAsLeader(taskKey: string, fn: (signal: AbortSignal) => void | Promise<void>): CleanupFn
  /** Host events, filtered by granted permission: schedule.changed / schedule.reminder (schedule:read),
   *  todos.changed (todos:read), notes.changed / notes.published (notes:read). */
  onHostEvent(type: string, cb: (payload: unknown) => void): CleanupFn

  // Declarative settings (manifest settings_schema), secrets included
  getSettings<T = Record<string, unknown>>(): Promise<T>

  // Isolated KV storage (Tier 1)
  storage: {
    get<T = unknown>(key: string): Promise<T | null>
    set(key: string, value: unknown, opts?: { secret?: boolean; localOnly?: boolean }): Promise<void>
    remove(key: string): Promise<void>
    keys(): Promise<string[]>
    /** Changes from other tabs of this browser or pulled by multi-device sync. */
    onChange(cb: (ev: StorageChange) => void): CleanupFn
  }

  // Tier 2 structured multi-device field-level HLC collections & content-addressed encrypted blobs
  db: PluginDBApi
  blobs: PluginBlobsApi

  // Host infrastructure
  /** Buffered cross-origin request through the host (JSON-wrapped result; response ≤ 10 MB). Prefer `net.fetch`. */
  fetch(url: string, init?: FetchInit): Promise<FetchResult>
  net: {
    fetch(input: string | URL | Request, init?: NetFetchInit): Promise<Response>
  }
  notify(input: { severity?: 'info' | 'ok' | 'warn' | 'error'; title: string; detail?: string; tab?: string; ref?: string }): Promise<void>
  tasks: {
    start(input: { title: string; stage?: string; tab?: string; ref?: string }): Promise<string>
    update(taskId: string, patch: { status?: 'running' | 'success' | 'error' | 'cancelled'; stage?: string; message?: string }): Promise<void>
  }
  activity: {
    log(input: { summary: string; detail?: string; severity?: 'info' | 'ok' | 'warn' | 'error'; tab?: string; ref?: string }): Promise<void>
  }
  schedule: {
    listEvents(fromISO: string, toISO: string): Promise<any[]>
    createEvent(ev: Record<string, unknown>): Promise<any>
    upsertExternalItem(
      externalId: string,
      item: { title: string; startAt: string; endAt: string; allDay?: boolean; remindMin?: number; done?: boolean; tab?: string; ref?: string },
    ): Promise<void>
    deleteExternalItem(externalId: string): Promise<void>
  }
  todos: {
    list(params?: Record<string, string>): Promise<any[]>
    create(todo: Record<string, unknown>): Promise<any>
    update(id: string, patch: Record<string, unknown>): Promise<any>
    remove(id: string): Promise<void>
  }
  notes: {
    search(q: string): Promise<{ id: string; title: string; parent_id: string; locked: boolean }[]>
    create(input: { parentId?: string; title: string; markdown: string }): Promise<any>
    append(noteId: string, markdown: string): Promise<any>
  }
  /** Present when the plugin was granted ai:invoke. */
  ai?: {
    complete(input: { system?: string; prompt: string; maxTokens?: number }): Promise<{ text: string; model: string }>
  }
}

export interface DashbordPluginModule {
  activate(ctx: DashbordPluginContext): CleanupFn | void | Promise<CleanupFn | void>
  deactivate?(): void | Promise<void>
}

export type DashbordConnectorContext = Omit<DashbordPluginContext, 'connector'> & { connector: ConnectorChannel }

export interface DashbordConnectorModule {
  activate(ctx: DashbordConnectorContext): CleanupFn | void | Promise<CleanupFn | void>
  deactivate?(): void | Promise<void>
}

// ---------------------------------------------------------------- host-side shapes (GET /api/plugins)

export interface SettingField {
  key: string
  type: 'text' | 'secret' | 'number' | 'boolean' | 'select'
  label: string
  description?: string
  default?: unknown
  min?: number
  max?: number
  options?: { value: string; label: string }[]
  placeholder?: string
}

export interface ManifestCapabilitySpec {
  id: string
  title: string
  description?: string
  effect?: 'read' | 'write' | 'privileged'
  visibility?: 'public' | 'compiled_only'
  permission_label?: string
}

export interface ManifestSlotSpec {
  id: string
  title: string
  kind: 'action' | 'slash-command' | 'data-source' | 'card' | string
  description?: string
}

export interface PluginManifest {
  manifest_version: number
  id: string
  name: string
  version: string
  description?: string
  author?: string
  homepage?: string
  min_host_version?: string
  entry: string
  style?: string
  icon?: string
  shadow_dom?: boolean
  activation_events?: string[]
  permissions: string[]
  host_permissions: string[]
  provides?: {
    capabilities?: ManifestCapabilitySpec[]
    slots?: ManifestSlotSpec[]
  }
  consumes?: {
    capabilities?: { id: string; optional?: boolean }[]
  }
  settings_schema?: SettingField[]
  contributes: {
    page?: { title: string; icon?: string; sub?: string; group?: string }
    widgets?: { id: string; title: string; description?: string; default_span?: number; allow_side?: boolean; priority?: number }[]
    right_dock?: { title: string; icon?: string; default_width?: number; persistent?: boolean }
    note_references?: { kind: string; label: string; mode: 'chip' | 'block' }[]
    slots?: { target: string; id: string; label: string; icon?: string; kind?: string }[]
  }
}

export type InstallState = 'ready' | 'pending_download' | 'local_only' | 'missing_dev_dir'

export interface PluginInfo {
  /** "connector" for dynamic external connectors shown through the plugin runtime. */
  kind?: 'plugin' | 'connector'
  /** Set for kind "connector". */
  connector?: DynamicConnectorInfo
  id: string
  name: string
  version: string
  description: string
  author: string
  source: 'github' | 'local' | 'dev'
  repo?: string
  ref?: string
  release_tag?: string
  dev_path?: string
  enabled: boolean
  manifest: PluginManifest
  granted_perms: string[]
  granted_hosts: string[]
  allow_local_network: boolean
  install_state: InstallState
  reload_nonce?: number
  asset_base: string
  warnings?: string[]
  installed_at: string
  updated_at: string
}

// ---------------------------------------------------------------- dynamic external connectors (GET /api/connectors/dynamic)

export interface ConnectorServiceSpec {
  exec: string
  args: string[]
  work_dir?: string
  env?: Record<string, string>
  autostart: boolean
  kind?: 'systemd' | 'launchd'
  ref?: string
  files?: string[]
}

export type ConnectorLocalState = 'pending_local' | 'pending_trust' | 'enabled' | 'disabled'

export interface ConnectorServiceRefInfo {
  kind: string
  scope: string
  ref: string
  name: string
}

export interface ConnectorInstallMethod {
  kind: 'docker' | 'brew' | 'github_release'
  image?: string
  ports?: string[]
  formula?: string
  repo?: string
  asset?: string
  bin?: string
  args?: string[]
}

export interface ConnectorInstallHints {
  homepage?: string
  install?: { docs?: string; methods?: ConnectorInstallMethod[] }
  services?: ConnectorServiceRefInfo[]
}

/** Managed connector process (workbench-managed-v1, supervised by the main process). */
export interface ManagedProcessInfo {
  state: 'starting' | 'running' | 'backoff' | 'crashed' | 'stopped'
  pid?: number
  transport?: 'unix' | 'tcp'
  version?: string
  restarts: number
  recent_crashes: number
  last_error?: string
  started_at?: string
  exited_at?: string
}

/** Managed part of a connector: synced source / version plus this device's install and process. */
export interface ManagedConnectorInfo {
  source: 'github' | 'local_archive'
  repo?: string
  installed_version?: string
  local_version?: string
  previous_version?: string
  installed: boolean
  allowed: boolean
  process?: ManagedProcessInfo
  installed_at?: string
  data_dir?: string
}

export interface DynamicConnectorInfo {
  id: string
  name: string
  scope: 'shared' | 'per_device'
  expected_manifest_id: string
  base_url: string
  manifest_path: string
  auth_type: 'none' | 'bearer' | 'basic' | 'header'
  auth_settings: Record<string, string>
  secrets_set: string[]
  granted_perms: string[]
  granted_hosts: string[]
  install_hints: ConnectorInstallHints
  /** "managed": installed from a package and run by the main process ("" / absent: external). */
  runtime_mode?: 'managed'
  managed?: ManagedConnectorInfo
  local_state: ConnectorLocalState
  trust_reason?: string
  effective_url: string
  local?: {
    override_base_url: string
    runtime_mode: 'external' | 'service' | 'managed'
    service_ref?: ConnectorServiceRefInfo
    dev_mode: boolean
    trusted_url: string
    manifest_fetched_at?: string
    service_spec?: ConnectorServiceSpec
    generated: boolean
  }
  status: ConnectorStatusInfo
  manifest: PluginManifest | null
  version?: string
  sync_path?: string
  settings_path?: string
  services?: ConnectorServiceRefInfo[]
  ui_nonce: number
  asset_base: string
  ui_mode?: 'esm' | 'iframe'
  iframe_path?: string
  iframe_embeddable?: boolean
  iframe_bridge?: boolean
  pending_perms: string[]
  pending_hosts: string[]
  created_at: string
  updated_at: string
}
