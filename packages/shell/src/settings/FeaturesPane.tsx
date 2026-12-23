import { useCallback, useEffect, useState, type ReactNode } from 'react'
import { Loader2 } from 'lucide-react'
import { Pill, Switch } from '@workbench/ui'
import { extensionGroup, shellModuleById, shellModuleGroups } from '../layout/modules'
import { useShellChrome } from '../services/chrome'
import { useFeatures, type FeatureState } from '../services/features'
import { shellApi } from '../services/host'
import { useLive } from '../services/live'
import type { SettingsPaneProps } from './types'

interface ManifestSwitch {
  id: string
  title: string
  description?: string
  kind: string
  enabled: boolean
}

function SwitchRow({ id, title, desc, enabled, isNew, busy, onChange }: { id: string; title: string; desc?: string; enabled: boolean; isNew?: boolean; busy: boolean; onChange: (next: boolean) => void }) {
  const Icon = shellModuleById(id)?.icon
  return (
    <div className="flex items-center justify-between gap-3 px-4 py-3">
      <div className="flex min-w-0 items-center gap-3">
        <div
          className={`flex h-8 w-8 shrink-0 items-center justify-center rounded-lg border ${
            enabled ? 'border-primary/30 bg-primary-soft text-primary' : 'border-hairline bg-canvas text-muted'
          }`}
        >
          {Icon && <Icon className="h-4 w-4" />}
        </div>
        <div className="min-w-0">
          <div className="flex items-center gap-2">
            <span className="font-medium text-ink">{title}</span>
            {isNew && <Pill tone="info">新</Pill>}
          </div>
          {desc && <div className="mt-0.5 truncate text-[12px] text-muted">{desc}</div>}
        </div>
      </div>
      <div className="flex shrink-0 items-center gap-2">
        {busy && <Loader2 className="h-3.5 w-3.5 animate-spin text-muted" />}
        <Switch checked={enabled} disabled={busy} label={`切换${title}`} onChange={onChange} />
      </div>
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
  const [others, setOthers] = useState<ManifestSwitch[]>([])

  const loadOthers = useCallback(async () => {
    if (!manifestSwitches) return
    try {
      const r = await shellApi<{ manifests?: ManifestSwitch[] }>('/api/modules')
      setOthers((r.manifests || []).filter((m) => m.kind !== 'system' && m.kind !== 'connector'))
    } catch {
      setOthers([])
    }
  }, [manifestSwitches])
  useEffect(() => {
    if (open) void loadOthers()
  }, [open, loadOthers])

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

  const requestDisable = (f: FeatureState) =>
    confirm({
      title: `停用「${f.title}」？`,
      description: '停用只隐藏本机入口并停止后台任务，所有数据均完整保留，多端同步不受影响，随时可重新启用。',
      impactItems: f.affects && f.affects.length > 0 ? f.affects : undefined,
      impactTitle: '停用后受影响的功能',
      confirmLabel: '确认停用',
      danger: true,
      onConfirm: () => applyToggle(f, false),
    } as any)

  const toggleManifest = async (m: ManifestSwitch, next: boolean) => {
    setBusyId(m.id)
    try {
      await shellApi(`/api/modules/${encodeURIComponent(m.id)}/toggle`, { method: 'PUT', body: JSON.stringify({ enabled: next }) })
      onNotify(`${next ? '已启用' : '已停用'}「${m.title}」`)
      refreshModules()
      await loadOthers()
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
  const extra = others.filter((m) => !featureIds.has(m.id))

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
              onChange={(next) => (next ? applyToggle(f, true) : requestDisable(f))}
            />
          ))}
        </Group>
      ))}
      {(ungrouped.length > 0 || extra.length > 0) && (
        <Group name={groups.length ? '其他模块' : '功能模块'}>
          {ungrouped.map((f) => (
            <SwitchRow key={f.id} id={f.id} title={f.title} desc={f.desc} enabled={f.enabled} isNew={f.is_new} busy={busyId === f.id} onChange={(next) => (next ? applyToggle(f, true) : requestDisable(f))} />
          ))}
          {extra.map((m) => (
            <SwitchRow key={m.id} id={m.id} title={m.title} desc={m.description} enabled={m.enabled} busy={busyId === m.id} onChange={(next) => void toggleManifest(m, next)} />
          ))}
        </Group>
      )}
      {groups.length === 0 && ungrouped.length === 0 && extra.length === 0 && <div className="text-center text-[12px] text-muted">当前没有可开关的模块。</div>}

      {footnote !== null && <div className="text-center text-[12px] text-muted">{footnote ?? '外部连接器与前端插件请在左侧「扩展中心（+）」中管理'}</div>}
    </div>
  )
}
