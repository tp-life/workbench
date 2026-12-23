import { createContext, Suspense, useCallback, useContext, useEffect, useMemo, useRef, useState, type ComponentType } from 'react'
import { Blocks, Cloud, Database, Maximize2, Minimize2, Network, Puzzle, Settings, ShieldCheck, Sparkles, Webhook, X } from 'lucide-react'
import { Pill, useFocusTrap, useFormGuard, usePresence } from '@workbench/ui'
import { AISettingsPane } from '../AISettingsPane'
import { APITokensPane } from '../APITokensPane'
import { CapabilityBusPanel } from '../CapabilityBusPanel'
import { ModuleDataExplorer } from '../ModuleDataPane'
import { SyncSettingsPane } from '../SyncSettingsPane'
import { shellModuleById, shellModules } from '../layout/modules'
import { pluginIcon } from '../plugins/icons'
import { ExtensionsPane } from '../plugins/kernelBridge'
import { isConnector, usePlugins } from '../plugins/store'
import { useFeatures } from '../services/features'
import { hostKey, shellApi } from '../services/host'
import { useHostUI } from '../services/hostUI'
import { emitSettingsChanged, extensionSettingsTab, moduleSettingsTab } from '../services/settingsBus'
import { ExtensionSettingsPane } from './ExtensionSettingsPane'
import { FeaturesPane } from './FeaturesPane'
import { GeneralPane, kernelPasswordApi } from './GeneralPane'
import { ModuleSchemaPane, type BackendManifest } from './ModuleSchemaPane'
import type { KernelSettingsEnv, SettingsCenterProps, SettingsPaneProps, SettingsTab, SettingsVisibilityEnv } from './types'

/*
 * The settings center (docs/plans/shell-convergence.md C6): a dialog with a grouped tab list on
 * the left and the pane on the right, a scope chip in every pane header, and a maximize toggle
 * remembered per browser. Tabs: the kernel's (below), the distribution's (config.tabs, replacing a
 * kernel tab with the same ID field by field), 「模块设置」 (module:<id>) and 「扩展与连接器设置」 (ext:<id>).
 */

const MODULE_GROUP = '模块设置'
const EXT_GROUP = '扩展与连接器设置'
const DEFAULT_GROUPS = ['面板', '跨模块能力与凭据', '扩展']
const LOCAL_ONLY = { label: '仅本机 · 不同步', tone: 'neutral' as const }

const EnvCtx = createContext<KernelSettingsEnv | null>(null)
const useEnv = () => useContext(EnvCtx)!

function KernelGeneral(p: SettingsPaneProps) {
  const env = useEnv()
  return <GeneralPane {...p} password={env.config.password || kernelPasswordApi} appName={env.brand.app_name} sections={env.config.generalSections || []} />
}

function KernelFeatures(p: SettingsPaneProps) {
  const env = useEnv()
  const footnote = env.config.featuresFootnote ?? (env.hasConnectorsCenter ? undefined : env.extensions ? '外部连接器与前端插件请在「插件与连接器」中管理' : null)
  return <FeaturesPane {...p} manifestSwitches={env.config.manifestSwitches} footnote={footnote} />
}

function useConfirm() {
  const ui = useHostUI()
  return useCallback(
    async (o: { title: string; description?: string; confirmLabel?: string; danger?: boolean }) =>
      (await ui.confirm({ title: o.title, description: o.description || '', confirmLabel: o.confirmLabel, tone: o.danger ? 'danger' : 'primary' })).confirmed,
    [ui],
  )
}

function KernelSync(p: SettingsPaneProps) {
  const env = useEnv()
  return <SyncSettingsPane open={p.open} events={env.events} focusRef={p.focusAction || undefined} onFocusHandled={p.onFocusHandled} onNotify={p.onNotify} />
}

function KernelAI(p: SettingsPaneProps) {
  const env = useEnv()
  const confirm = useConfirm()
  return <AISettingsPane events={env.events} onNotify={p.onNotify} confirm={confirm} onSaved={() => emitSettingsChanged('ai')} />
}

function KernelTokens(p: SettingsPaneProps) {
  const confirm = useConfirm()
  return <APITokensPane onNotify={p.onNotify} confirm={confirm} />
}

function KernelData(p: SettingsPaneProps) {
  const env = useEnv()
  return <ModuleDataExplorer open={p.open} onNotify={p.onNotify} moduleTitle={(id) => shellModuleById(id)?.label || env.modules.find((m) => m.id === id)?.title} />
}

function KernelExtensions(p: SettingsPaneProps) {
  return <ExtensionsPane notify={p.onNotify} />
}

function KernelBus() {
  return <CapabilityBusPanel runtime={useEnv().broker} />
}

/** The kernel's tabs (a distribution replaces fields by ID, or hides them with config.hide). */
export const KERNEL_SETTINGS_TABS: SettingsTab[] = [
  {
    id: 'general',
    group: '面板',
    order: 10,
    label: '常规与本机',
    icon: Settings,
    title: '常规与本机设置',
    description: '外观主题与面板访问口令。',
    syncBadge: LOCAL_ONLY,
    Pane: KernelGeneral,
  },
  {
    id: 'features',
    group: '面板',
    order: 20,
    label: '功能模块',
    icon: Blocks,
    title: '功能模块开关',
    description: '按本机需要启用或停用内置模块，停用后所有数据完整保留。',
    syncBadge: LOCAL_ONLY,
    Pane: KernelFeatures,
  },
  {
    id: 'sync',
    group: '面板',
    order: 40,
    label: '同步与备份',
    icon: Cloud,
    title: '同步与备份',
    description: '配置云端对象存储、选择同步模块、处理冲突与时间点恢复。',
    syncBadge: { label: '配置仅本机', tone: 'neutral' },
    visible: (e) => e.manifests.some((m) => m.id === 'sync' && m.enabled),
    Pane: KernelSync,
  },
  {
    id: 'ai',
    group: '跨模块能力与凭据',
    order: 10,
    label: 'AI 模型',
    icon: Sparkles,
    title: 'AI 模型配置',
    description: '全局共享的语言模型配置，供各模块与插件共用。',
    visible: (e) => e.manifests.some((m) => m.id === 'ai' && m.enabled),
    Pane: KernelAI,
  },
  {
    id: 'tokens',
    group: '跨模块能力与凭据',
    order: 50,
    label: '接入令牌',
    icon: Webhook,
    title: '接入令牌',
    description: '浏览器扩展与脚本用接入令牌访问各模块开放的少数接口。',
    syncBadge: { label: '令牌仅本机', tone: 'neutral' },
    Pane: KernelTokens,
  },
  {
    id: 'data-collections',
    group: '跨模块能力与凭据',
    order: 60,
    label: '结构化数据底座',
    icon: Database,
    title: '结构化模块数据底座（Tier 2）',
    description: '浏览与自检轻量模块及授权插件的多端字段级 HLC 同步集合、配额使用率与加密 Blob 状态。',
    syncBadge: { label: '随「结构化模块数据底座」同步 · 支持 localOnly 本机集合', tone: 'info' },
    Pane: KernelData,
  },
  {
    id: 'extensions',
    group: '扩展',
    order: 10,
    label: '插件与连接器',
    icon: Puzzle,
    title: '前端插件与外部连接器',
    description: '安装、启用与授权前端插件和动态外部连接器。',
    visible: (e) => e.extensions && !e.hasConnectorsCenter,
    Pane: KernelExtensions,
  },
  {
    id: 'bus',
    group: '扩展',
    order: 20,
    label: '能力总线',
    icon: Network,
    title: '模块能力与插槽总线实时拓扑',
    description: '已激活模块注册的版本化能力、门控状态、插槽注入数与累计跨模块调用。',
    visible: (e) => !e.hasConnectorsCenter,
    Pane: KernelBus,
  },
]

/** Old tab IDs that still open their page. */
const TAB_ALIASES: Record<string, string> = { data: 'data-collections' }

/** Kernel tabs merged with the distribution's (same ID: field by field), hidden ones dropped. */
export function resolveSettingsTabs(env: Pick<KernelSettingsEnv, 'config' | 'extraTabs'>): SettingsTab[] {
  const hide = new Set(env.config.hide || [])
  const byId = new Map<string, SettingsTab>()
  for (const t of KERNEL_SETTINGS_TABS) if (!hide.has(t.id)) byId.set(t.id, t)
  for (const t of [...(env.config.tabs || []), ...(env.extraTabs || [])]) {
    const base = byId.get(t.id)
    byId.set(t.id, base ? { ...base, ...t } : t)
  }
  return [...byId.values()]
}

interface NavItem {
  id: string
  label: string
  icon?: ComponentType<{ className?: string }>
  title: string
  description?: string
  syncBadge?: SettingsTab['syncBadge']
  tab?: SettingsTab
  /** module:<id> / ext:<id> entries */
  render?: (p: SettingsPaneProps) => React.ReactNode
}

function useManifests(open: boolean) {
  const [manifests, setManifests] = useState<BackendManifest[]>([])
  const [values, setValues] = useState<Record<string, Record<string, any>>>({})
  const [loaded, setLoaded] = useState(false)
  useEffect(() => {
    if (!open) return
    let gone = false
    void (async () => {
      const mods = await shellApi<{ manifests?: BackendManifest[] }>('/api/modules').catch(() => ({ manifests: [] as BackendManifest[] }))
      const list = mods.manifests || []
      // Only kernel-core hosts serve module settings; ask only when some module declares fields.
      const wantsValues = list.some((m) => m.enabled && (m.settings_schema?.length || 0) > 0)
      const settings = wantsValues ? await shellApi<{ module_settings?: Record<string, Record<string, any>> }>('/api/settings').catch(() => ({ module_settings: {} })) : { module_settings: {} }
      if (gone) return
      setManifests(list)
      setValues(settings.module_settings || {})
      setLoaded(true)
    })()
    return () => {
      gone = true
    }
  }, [open])
  return { manifests, values, loaded }
}

/** The 「模块设置」 group: distribution panes, declaration panes and backend schemas of enabled modules, in sidebar order. */
function useModuleNav(env: KernelSettingsEnv, manifests: BackendManifest[], values: Record<string, Record<string, any>>): NavItem[] {
  const { enabled } = useFeatures()
  return useMemo(() => {
    const ids: string[] = []
    const add = (id: string) => !ids.includes(id) && ids.push(id)
    const defs = new Map((env.config.moduleSettings || []).map((d) => [d.id, d]))
    const decls = new Map(env.modules.map((m) => [m.id, m]))
    const mans = new Map(manifests.map((m) => [m.id, m]))
    for (const d of env.config.moduleSettings || []) if (enabled(d.id)) add(d.id)
    for (const m of env.modules) if (m.SettingsPane && enabled(m.id) && mans.get(m.id)?.enabled !== false) add(m.id)
    for (const m of manifests) if (m.enabled && m.kind !== 'system' && (m.settings_schema?.length || 0) > 0) add(m.id)
    const order = shellModules().modules.map((m) => m.id)
    const rank = (id: string) => {
      const i = order.indexOf(id)
      return i < 0 ? order.length + ids.indexOf(id) : i
    }
    ids.sort((a, b) => rank(a) - rank(b))
    return ids.map((id): NavItem => {
      const meta = shellModuleById(id)
      const decl = decls.get(id)
      const man = mans.get(id)
      const def = defs.get(id)
      const label = meta?.label || decl?.title || man?.title || id
      const Pane = def?.Pane
      return {
        id: moduleSettingsTab(id),
        label,
        icon: meta?.icon || (decl?.iconComponent as any) || Blocks,
        title: `${label}设置`,
        description: def?.description || man?.description || decl?.subtitle,
        syncBadge: def?.syncBadge,
        render: () =>
          Pane ? <Pane key={id} /> : <ModuleSchemaPane key={id} manifest={man} values={values[id] || {}} CustomPane={decl?.SettingsPane} ctx={env.makeContext(id)} />,
      }
    })
  }, [env, manifests, values, enabled])
}

/** The 「扩展与连接器设置」 group: enabled plugins & trusted dynamic connectors with settings. */
function useExtensionNav(): NavItem[] {
  const { plugins, runtime } = usePlugins()
  return useMemo(() => {
    const items: NavItem[] = []
    for (const p of plugins) {
      if (!p.enabled) continue
      const conn = isConnector(p)
      if (conn && p.connector?.local_state !== 'enabled') continue
      const hasSchema = (p.manifest?.settings_schema?.length || 0) > 0
      const hasCustom = !!runtime[p.id]?.settings
      if (!hasSchema && !hasCustom) continue
      items.push({
        id: extensionSettingsTab(p.id),
        label: p.name,
        icon: pluginIcon(p) as any,
        title: `${p.name}设置`,
        description: p.description || (conn ? '通过宿主同源代理管理外部连接器配置。' : '管理已安装前端插件的声明式与自定义配置。'),
        syncBadge: conn ? { label: '代理读写上游程序 · 密钥掩码保护', tone: 'neutral' } : { label: '随「前端插件」同步 · 机密项受凭据开关控制', tone: 'info' },
        render: (props) => <ExtensionSettingsPane key={p.id} plugin={p} onNotify={props.onNotify} />,
      })
    }
    return items
  }, [plugins, runtime])
}

export function SettingsCenter({ open, initialTab, focusAction, onFocusHandled, authStatus, onClose, onUpdated, onNotify, onTabChange, env }: SettingsCenterProps & { env: KernelSettingsEnv }) {
  const [tab, setTabState] = useState<string>(TAB_ALIASES[initialTab] || initialTab || 'general')
  const presence = usePresence(open, 140)
  const maxKey = hostKey(':panel-settings-maximized')
  // Remembered per browser: the settings window can be maximized for long panes.
  const [maximized, setMaximized] = useState(() => {
    try {
      return localStorage.getItem(maxKey) === '1'
    } catch {
      return false
    }
  })
  const toggleMaximized = () =>
    setMaximized((v) => {
      try {
        localStorage.setItem(maxKey, v ? '0' : '1')
      } catch {
        // ignore
      }
      return !v
    })

  useEffect(() => {
    if (open) setTabState(TAB_ALIASES[initialTab] || initialTab || 'general')
  }, [open, initialTab])

  const { manifests, values, loaded } = useManifests(open)
  const { enabled } = useFeatures()
  const visEnv: SettingsVisibilityEnv = { manifests, enabled, hasConnectorsCenter: env.hasConnectorsCenter, extensions: env.extensions }
  const allTabs = useMemo(() => resolveSettingsTabs(env), [env])
  const staticTabs = allTabs.filter((t) => !t.visible || t.visible(visEnv))
  const moduleNav = useModuleNav(env, manifests, values)
  const extNav = useExtensionNav()

  const groupOrder = env.config.groups || DEFAULT_GROUPS
  const groups: { group: string; items: NavItem[] }[] = []
  const toItem = (t: SettingsTab): NavItem => ({ id: t.id, label: t.label, icon: t.icon, title: t.title || t.label, description: t.description, syncBadge: t.syncBadge, tab: t })
  const groupNames = [...groupOrder, ...staticTabs.map((t) => t.group || '面板').filter((g) => !groupOrder.includes(g))]
  for (const g of [...new Set(groupNames)]) {
    const items = staticTabs
      .filter((t) => (t.group || '面板') === g)
      .sort((a, b) => (a.order ?? 1000) - (b.order ?? 1000))
      .map(toItem)
    if (items.length) groups.push({ group: g, items })
  }
  if (moduleNav.length) groups.push({ group: MODULE_GROUP, items: moduleNav })
  if (extNav.length) groups.push({ group: EXT_GROUP, items: extNav })
  const flat = groups.flatMap((g) => g.items)

  // A tab that is not listed: module / extension tabs show a note; others open the general tab
  // (tabs whose visibility depends on the manifests wait for them).
  const isEntryTab = tab.startsWith('module:') || tab.startsWith('ext:')
  const listed = flat.find((it) => it.id === tab)
  const pending = !listed && !loaded && allTabs.some((t) => t.id === tab)
  const current = listed || (isEntryTab || pending ? undefined : flat.find((it) => it.id === 'general'))
  const shownTab = listed ? tab : isEntryTab || pending ? tab : current?.id || 'general'
  const header = current || flat.find((it) => it.id === 'general') || flat[0]

  useEffect(() => {
    if (open) onTabChange?.(shownTab)
  }, [open, shownTab, onTabChange])

  const setTab = useCallback((id: string) => setTabState(TAB_ALIASES[id] || id), [])
  const handleFocus = useCallback(() => onFocusHandled?.(), [onFocusHandled])
  const notify = useCallback((msg: string, isError?: boolean) => onNotify(msg, isError), [onNotify])

  const form = useFormGuard(open, onClose)
  const layerRef = useRef<HTMLDivElement | null>(null)
  useFocusTrap(layerRef, open)

  if (!presence.mounted) return null

  const paneProps: SettingsPaneProps = {
    open: open,
    focusAction,
    onFocusHandled: handleFocus,
    onNotify: notify,
    onClose,
    setTab,
    authStatus,
    onUpdated,
  }

  let body: React.ReactNode = null
  if (listed?.tab?.Pane) {
    const P = listed.tab.Pane
    body = <P key={listed.id} {...paneProps} />
  } else if (listed?.tab?.render) {
    body = listed.tab.render({ close: onClose, notify })
  } else if (listed?.render) {
    body = listed.render(paneProps)
  } else if (pending) {
    body = <div className="ui-skeleton h-48 rounded-xl" />
  } else if (tab.startsWith('module:')) {
    body = <div className="text-[13px] text-muted">该模块未启用，或没有可设置的项目。</div>
  } else if (tab.startsWith('ext:')) {
    body = <div className="text-[13px] text-muted">该插件或外部连接器未在本机启用，或没有可配置的选项。</div>
  } else if (current?.tab?.Pane) {
    const P = current.tab.Pane
    body = <P key={current.id} {...paneProps} />
  }

  return (
    <EnvCtx.Provider value={env}>
      <div
        ref={layerRef}
        data-state={presence.state}
        className="ui-overlay fixed inset-0 z-50 flex items-center justify-center p-2 sm:p-4"
        onMouseDown={(e) => e.target === e.currentTarget && form.requestClose()}
        {...form.formProps}
      >
        <div
          role="dialog"
          aria-modal="true"
          aria-label={env.config.title || '面板设置'}
          className={`flex w-full flex-col overflow-hidden rounded-2xl border border-hairline bg-canvas shadow-2xl transition-[max-width,height] duration-200 ${
            maximized ? 'h-full max-w-none' : 'h-[min(920px,94dvh)] max-w-[1240px] sm:h-[min(920px,92dvh)]'
          }`}
        >
          {/* Top bar */}
          <div className="flex items-center justify-between gap-3 border-b border-hairline-soft px-4 py-3 sm:px-5 sm:py-3.5">
            <div className="flex items-center gap-2 font-semibold text-ink">
              <ShieldCheck className="h-4 w-4 text-tone-ok" />
              <span>{env.config.title || '面板设置'}</span>
            </div>
            <div className="flex items-center gap-1">
              <button
                type="button"
                onClick={toggleMaximized}
                aria-label={maximized ? '还原窗口' : '最大化窗口'}
                title={maximized ? '还原窗口' : '最大化窗口'}
                className="ui-icon-btn hidden h-7 w-7 sm:inline-flex"
              >
                {maximized ? <Minimize2 className="h-4 w-4" /> : <Maximize2 className="h-4 w-4" />}
              </button>
              <button type="button" onClick={onClose} aria-label="关闭" className="ui-icon-btn h-7 w-7">
                <X className="h-4 w-4" />
              </button>
            </div>
          </div>

          {/* Body: grouped left sidebar + right content pane */}
          <div className="flex min-h-0 flex-1 flex-col md:flex-row">
            <aside className="shrink-0 border-b border-hairline-soft bg-surface/60 p-2.5 md:w-60 md:overflow-y-auto md:border-b-0 md:border-r md:p-3">
              <div className="flex gap-1 overflow-x-auto md:flex-col md:gap-4">
                {groups.map((grp) => (
                  <div key={grp.group} className="flex shrink-0 items-center gap-1 md:flex-col md:items-stretch md:gap-0.5">
                    <div className="hidden px-2.5 pb-1 pt-0.5 text-[11px] font-medium tracking-wide text-muted-soft md:block">{grp.group}</div>
                    {grp.items.map((it) => {
                      const Icon = it.icon
                      const active = shownTab === it.id
                      return (
                        <button
                          key={it.id}
                          type="button"
                          onClick={() => setTab(it.id)}
                          className={`flex shrink-0 items-center gap-2 rounded-lg px-2.5 py-2 text-left text-[13px] transition-colors ${
                            active ? 'bg-primary-soft font-medium text-primary' : 'text-body hover:bg-surface-strong/70 hover:text-ink'
                          }`}
                        >
                          {Icon && <Icon className="h-4 w-4 shrink-0" />}
                          <span className="truncate">{it.label}</span>
                        </button>
                      )
                    })}
                  </div>
                ))}
              </div>
            </aside>

            <div className="min-h-0 flex-1 overflow-y-auto p-4 sm:p-5">
              {/* Capped width so forms stay readable when the window is maximized. */}
              <div className="mx-auto w-full max-w-[1080px]">
                {/* Unified pane header with sync scope badge */}
                {header && (
                  <div className="mb-4 flex flex-wrap items-start justify-between gap-2 border-b border-hairline-soft pb-3.5">
                    <div>
                      <h2 className="text-[15px] font-semibold text-ink">{header.title}</h2>
                      {header.description && <p className="mt-0.5 text-[12px] text-muted">{header.description}</p>}
                    </div>
                    {header.syncBadge && <Pill tone={header.syncBadge.tone}>{header.syncBadge.label}</Pill>}
                  </div>
                )}
                <Suspense fallback={<div className="ui-skeleton h-48 rounded-xl" />}>{body}</Suspense>
              </div>
            </div>
          </div>
        </div>
      </div>
    </EnvCtx.Provider>
  )
}
