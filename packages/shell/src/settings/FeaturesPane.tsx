import { useCallback, useEffect, useMemo, useState, type ReactNode } from 'react'
import { ChevronDown, ChevronRight, Loader2 } from 'lucide-react'
import type { ModuleFrontendManifest } from '@workbench/sdk'
import { Pill, Switch } from '@workbench/ui'
import { extensionGroup, shellModuleById, shellModuleGroups } from '../layout/modules'
import { useShellChrome } from '../services/chrome'
import { useFeatures, type FeatureState } from '../services/features'
import { shellApi } from '../services/host'
import { useLive } from '../services/live'
import { getSlotHostBroker } from '../slotBroker'
import type { SettingsPaneProps } from './types'

interface ManifestSwitch {
  id: string
  title: string
  description?: string
  kind: string
  enabled: boolean
  capabilities?: { id: string; title?: string }[]
  consumes?: { id: string; optional?: boolean }[]
  subscribes?: string[]
  requires_host?: { kind: string; name: string; optional?: boolean; degradation?: string }[]
  surface?: { route_count?: number; sync?: { module_id: string } }
}

interface ModuleContractSummary {
  backendCaps: number
  frontendCaps: number
  slots: number
  routeCount: number
  hasSync: boolean
  deps: string[]
  hostReqs: { kind: string; name: string; optional?: boolean; degradation?: string }[]
}

const HOST_LABELS: Record<string, string> = {
  ai: 'AI 服务',
  'ai.asr': '语音转写',
  tokens: 'API Token',
  proxy: '网络代理',
  objstore: '对象存储',
  blob_channel: '同步文件通道',
  device_info: '设备信息',
  'net.private': '内网访问',
  exec: '本机命令执行',
  local_build: '本机构建',
}

function prefixOf(id: string): string {
  const idx = id.indexOf('.')
  return idx > 0 ? id.slice(0, idx) : ''
}

function buildSummaries(
  backend: ManifestSwitch[],
  frontend: ModuleFrontendManifest[],
  knownIds: Set<string>,
): { byId: Map<string, ModuleContractSummary>; dependedBy: Map<string, string[]> } {
  const bMap = new Map(backend.map((m) => [m.id, m]))
  const fMap = new Map(frontend.map((m) => [m.id, m]))
  const allIds = new Set<string>([...knownIds, ...bMap.keys(), ...fMap.keys()])
  const byId = new Map<string, ModuleContractSummary>()
  const dependedBy = new Map<string, string[]>()

  for (const id of allIds) {
    const bm = bMap.get(id)
    const fm = fMap.get(id)
    const depSet = new Set<string>()
    for (const c of bm?.consumes || []) {
      const p = prefixOf(c.id)
      if (p && p !== id && knownIds.has(p)) depSet.add(p)
    }
    for (const ev of bm?.subscribes || []) {
      const p = prefixOf(ev)
      if (p && p !== id && knownIds.has(p)) depSet.add(p)
    }
    for (const c of fm?.consumes || []) {
      const p = prefixOf(c.id)
      if (p && p !== id && knownIds.has(p)) depSet.add(p)
    }
    for (const item of fm?.contributes || []) {
      const p = prefixOf(item.target)
      if (p && p !== id && knownIds.has(p)) depSet.add(p)
    }
    const deps = Array.from(depSet).sort()
    for (const dep of deps) {
      const list = dependedBy.get(dep) || []
      list.push(id)
      dependedBy.set(dep, list)
    }
    byId.set(id, {
      backendCaps: bm?.capabilities?.length || 0,
      frontendCaps: fm?.provides?.length || 0,
      slots: fm?.slots?.length || 0,
      routeCount: bm?.surface?.route_count || 0,
      hasSync: Boolean(bm?.surface?.sync?.module_id),
      deps,
      hostReqs: bm?.requires_host || [],
    })
  }
  return { byId, dependedBy }
}

function SwitchRow({
  id,
  title,
  desc,
  enabled,
  isNew,
  busy,
  summary,
  titleOf,
  enabledOf,
  onChange,
}: {
  id: string
  title: string
  desc?: string
  enabled: boolean
  isNew?: boolean
  busy: boolean
  summary?: ModuleContractSummary
  titleOf: (modId: string) => string
  enabledOf: (modId: string) => boolean
  onChange: (next: boolean) => void
}) {
  const Icon = shellModuleById(id)?.icon
  const [expanded, setExpanded] = useState(false)
  const providesCount = (summary?.backendCaps || 0) + (summary?.frontendCaps || 0) + (summary?.slots || 0)
  const depsCount = (summary?.deps.length || 0) + (summary?.hostReqs.length || 0)
  const hasDetail = providesCount > 0 || depsCount > 0 || (summary?.routeCount || 0) > 0 || Boolean(summary?.hasSync)

  return (
    <div className="px-4 py-3">
      <div className="flex items-center justify-between gap-3">
        <div className="flex min-w-0 items-center gap-3">
          <div
            className={`flex h-8 w-8 shrink-0 items-center justify-center rounded-lg border ${
              enabled ? 'border-primary/30 bg-primary-soft text-primary' : 'border-hairline bg-canvas text-muted'
            }`}
          >
            {Icon && <Icon className="h-4 w-4" />}
          </div>
          <div className="min-w-0">
            <div className="flex flex-wrap items-center gap-2">
              <span className="font-medium text-ink">{title}</span>
              {isNew && <Pill tone="info">新</Pill>}
              {hasDetail && (
                <button
                  type="button"
                  onClick={() => setExpanded((v) => !v)}
                  className="inline-flex items-center gap-0.5 rounded px-1.5 py-0.5 text-[11px] text-muted transition-colors hover:bg-surface hover:text-ink"
                >
                  {expanded ? <ChevronDown className="h-3 w-3" /> : <ChevronRight className="h-3 w-3" />}
                  <span>
                    {providesCount > 0 ? `提供 ${providesCount}` : '契约'}
                    {depsCount > 0 ? ` · 依赖 ${depsCount}` : ''}
                  </span>
                </button>
              )}
            </div>
            {desc && <div className="mt-0.5 truncate text-[12px] text-muted">{desc}</div>}
          </div>
        </div>
        <div className="flex shrink-0 items-center gap-2">
          {busy && <Loader2 className="h-3.5 w-3.5 animate-spin text-muted" />}
          <Switch checked={enabled} disabled={busy} label={`切换${title}`} onChange={onChange} />
        </div>
      </div>
      {expanded && summary && (
        <div className="mt-2.5 ml-11 space-y-1.5 rounded-lg border border-hairline-soft bg-surface/60 px-3 py-2 text-[11px] text-muted">
          <div className="flex flex-wrap items-center gap-1.5">
            <span className="font-medium text-ink/80">对外提供：</span>
            {summary.backendCaps > 0 && <Pill tone="muted">后端能力 {summary.backendCaps}</Pill>}
            {summary.frontendCaps > 0 && <Pill tone="muted">前端能力 {summary.frontendCaps}</Pill>}
            {summary.slots > 0 && <Pill tone="muted">开放插槽 {summary.slots}</Pill>}
            {summary.routeCount > 0 && <Pill tone="muted">接口 {summary.routeCount}</Pill>}
            {summary.hasSync && <Pill tone="ok">支持多端同步</Pill>}
            {providesCount === 0 && summary.routeCount === 0 && !summary.hasSync && <span>无跨模块导出</span>}
          </div>
          {summary.deps.length > 0 && (
            <div className="flex flex-wrap items-center gap-1.5">
              <span className="font-medium text-ink/80">协作模块：</span>
              {summary.deps.map((dep) => (
                <Pill key={dep} tone={enabledOf(dep) ? 'info' : 'muted'}>
                  {titleOf(dep)}
                  {!enabledOf(dep) ? '（已停用）' : ''}
                </Pill>
              ))}
            </div>
          )}
          {summary.hostReqs.length > 0 && (
            <div className="flex flex-wrap items-center gap-1.5">
              <span className="font-medium text-ink/80">宿主服务：</span>
              {summary.hostReqs.map((hr) => (
                <span key={`${hr.kind}:${hr.name}`} title={hr.degradation || undefined}>
                  <Pill tone={hr.optional ? 'muted' : 'warn'}>
                    {HOST_LABELS[hr.name] || hr.name}
                    {hr.optional ? '（可选）' : ''}
                  </Pill>
                </span>
              ))}
            </div>
          )}
        </div>
      )}
    </div>
  )
}

function Group({ name, children }: { name: string; children: ReactNode }) {
  return (
    <div className="overflow-hidden rounded-xl border border-hairline bg-canvas">
      <div className="border-b border-hairline-soft bg-surface px-4 py-2 text-[12px] font-medium text-muted">{name}</div>
      <div className="divide-y divide-hairline-soft">{children}</div>
    </div>
  )
}

/**
 * Module switches of this device (GET/PUT /api/features), grouped like the sidebar. With
 * `manifestSwitches`, backend modules outside the feature catalog get a switch too
 * (PUT /api/modules/<id>/toggle).
 */
export function FeaturesPane({ onNotify, open, manifestSwitches, footnote }: SettingsPaneProps & { manifestSwitches?: boolean; footnote?: ReactNode }) {
  const { features, setFeature } = useFeatures()
  const { refreshModules, confirm } = useShellChrome()
  const { reloadSummary } = useLive()
  const [busyId, setBusyId] = useState<string | null>(null)
  const [manifests, setManifests] = useState<ManifestSwitch[]>([])

  const loadManifests = useCallback(async () => {
    try {
      const r = await shellApi<{ manifests?: ManifestSwitch[] }>('/api/modules')
      setManifests((r.manifests || []).filter((m) => m.kind !== 'system' && m.kind !== 'connector'))
    } catch {
      setManifests([])
    }
  }, [])
  useEffect(() => {
    if (open) void loadManifests()
  }, [open, loadManifests])

  const titleById = useMemo(() => {
    const map = new Map<string, string>()
    for (const m of manifests) map.set(m.id, m.title || m.id)
    for (const f of features) map.set(f.id, f.title || f.id)
    return map
  }, [features, manifests])

  const enabledById = useMemo(() => {
    const map = new Map<string, boolean>()
    for (const m of manifests) map.set(m.id, m.enabled)
    for (const f of features) map.set(f.id, f.enabled)
    return map
  }, [features, manifests])

  const { byId: summaryById, dependedBy } = useMemo(() => {
    const known = new Set<string>([...features.map((f) => f.id), ...manifests.map((m) => m.id)])
    const frontend = getSlotHostBroker()?.getFrontendManifests() || []
    return buildSummaries(manifests, frontend, known)
  }, [features, manifests])

  const titleOf = useCallback((id: string) => titleById.get(id) || id, [titleById])
  const enabledOf = useCallback((id: string) => enabledById.get(id) ?? true, [enabledById])

  const applyToggle = async (f: FeatureState, next: boolean) => {
    setBusyId(f.id)
    try {
      const updated = await setFeature(f.id, next)
      refreshModules()
      reloadSummary().catch(() => {})
      if (next) {
        onNotify(updated?.has_widgets ? `已启用「${f.title}」，已添加到工作台` : `已启用「${f.title}」`)
      } else {
        onNotify(`已停用「${f.title}」（数据完整保留，可随时重新启用）`)
      }
    } catch (e: any) {
      onNotify(`切换失败：${e.message}`, true)
    } finally {
      setBusyId(null)
    }
  }

  const requestDisable = (f: FeatureState) => {
    const dynamicImpacts = (dependedBy.get(f.id) || [])
      .filter((depId) => enabledOf(depId))
      .map((depId) => `「${titleOf(depId)}」依赖本模块的跨模块能力或插槽（停用后自动降级）`)
    const mergedImpacts = Array.from(new Set([...(f.affects || []), ...dynamicImpacts]))
    return confirm({
      title: `停用「${f.title}」？`,
      description: '停用只隐藏本机入口并停止后台任务，所有数据均完整保留，多端同步不受影响，随时可重新启用。',
      impactItems: mergedImpacts.length > 0 ? mergedImpacts : undefined,
      impactTitle: '停用后受影响的功能',
      confirmLabel: '确认停用',
      danger: true,
      onConfirm: () => applyToggle(f, false),
    } as any)
  }

  const toggleManifest = async (m: ManifestSwitch, next: boolean) => {
    setBusyId(m.id)
    try {
      await shellApi(`/api/modules/${encodeURIComponent(m.id)}/toggle`, { method: 'PUT', body: JSON.stringify({ enabled: next }) })
      onNotify(`${next ? '已启用' : '已停用'}「${m.title}」`)
      refreshModules()
      await loadManifests()
    } catch (e: any) {
      onNotify(`切换失败：${e.message}`, true)
    } finally {
      setBusyId(null)
    }
  }

  const controllable = features.filter((f) => !f.locked)
  const ext = extensionGroup()
  const listed = shellModuleGroups().filter((g) => g !== ext)
  const unlisted = [...new Set(controllable.map((f) => f.group).filter((g) => g && g !== ext && !listed.includes(g)))]
  const groups = [...listed, ...unlisted]
    .map((g) => ({ name: g, items: controllable.filter((f) => f.group === g) }))
    .filter((g) => g.items.length > 0)
  const ungrouped = controllable.filter((f) => !f.group)
  const featureIds = new Set(features.map((f) => f.id))
  const extra = manifestSwitches ? manifests.filter((m) => !featureIds.has(m.id)) : []

  return (
    <div className="space-y-4 text-[13px]">
      {groups.map((grp) => (
        <Group key={grp.name} name={grp.name}>
          {grp.items.map((f) => (
            <SwitchRow
              key={f.id}
              id={f.id}
              title={f.title}
              desc={f.desc}
              enabled={f.enabled}
              isNew={f.is_new}
              busy={busyId === f.id}
              summary={summaryById.get(f.id)}
              titleOf={titleOf}
              enabledOf={enabledOf}
              onChange={(next) => (next ? applyToggle(f, true) : requestDisable(f))}
            />
          ))}
        </Group>
      ))}
      {(ungrouped.length > 0 || extra.length > 0) && (
        <Group name={groups.length ? '其他模块' : '功能模块'}>
          {ungrouped.map((f) => (
            <SwitchRow
              key={f.id}
              id={f.id}
              title={f.title}
              desc={f.desc}
              enabled={f.enabled}
              isNew={f.is_new}
              busy={busyId === f.id}
              summary={summaryById.get(f.id)}
              titleOf={titleOf}
              enabledOf={enabledOf}
              onChange={(next) => (next ? applyToggle(f, true) : requestDisable(f))}
            />
          ))}
          {extra.map((m) => (
            <SwitchRow
              key={m.id}
              id={m.id}
              title={m.title}
              desc={m.description}
              enabled={m.enabled}
              busy={busyId === m.id}
              summary={summaryById.get(m.id)}
              titleOf={titleOf}
              enabledOf={enabledOf}
              onChange={(next) => void toggleManifest(m, next)}
            />
          ))}
        </Group>
      )}
      {groups.length === 0 && ungrouped.length === 0 && extra.length === 0 && <div className="text-center text-[12px] text-muted">当前没有可开关的模块。</div>}

      {footnote !== null && <div className="text-center text-[12px] text-muted">{footnote ?? '外部连接器与前端插件请在左侧「扩展中心（+）」中管理'}</div>}
    </div>
  )
}
