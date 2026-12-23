import { useState, type ComponentType } from 'react'
import { Pill, Switch } from '@workbench/ui'
import type { WorkbenchModuleContext } from '@workbench/sdk'
import { useHostUI } from '../services/hostUI'
import { shellApi } from '../services/host'
import { emitSettingsChanged, moduleSettingsTab } from '../services/settingsBus'

/** A setting a backend module declares in its manifest (kernel core: GET /api/modules, /api/settings). */
export interface BackendSettingField {
  key: string
  type: 'text' | 'secret' | 'number' | 'boolean' | 'select'
  label: string
  description?: string
  default?: any
  options?: { value: string; label: string }[]
}

export interface BackendManifest {
  id: string
  title: string
  description?: string
  kind: string
  enabled: boolean
  settings_schema?: BackendSettingField[]
  capabilities?: { id: string; title: string; effect?: string }[]
}

/**
 * A module's settings in the kernel form: the declaration's SettingsPane (with the module's ctx)
 * and the fields of the backend manifest's settings_schema (saved to PUT /api/settings).
 */
export function ModuleSchemaPane({
  manifest,
  values: initialValues,
  CustomPane,
  ctx,
}: {
  manifest?: BackendManifest
  values: Record<string, any>
  CustomPane?: ComponentType<{ ctx: WorkbenchModuleContext }>
  ctx: WorkbenchModuleContext
}) {
  const ui = useHostUI()
  const [vals, setVals] = useState<Record<string, any>>(initialValues)
  const [drafts, setDrafts] = useState<Record<string, string>>({})
  const schema = manifest?.settings_schema || []
  const title = manifest?.title || ctx.moduleId

  const persist = async (next: Record<string, any>) => {
    setVals(next)
    try {
      await shellApi('/api/settings', { method: 'PUT', body: JSON.stringify({ module_id: manifest!.id, values: next }) })
      ui.toast({ tone: 'ok', message: `已保存 ${title} 配置` })
      emitSettingsChanged(moduleSettingsTab(manifest!.id))
    } catch (err: any) {
      ui.toast({ tone: 'error', message: err?.message || `保存 ${title} 配置失败` })
    }
  }

  return (
    <div className="space-y-4 text-[13px]">
      {manifest?.capabilities && manifest.capabilities.length > 0 && (
        <div className="flex flex-wrap gap-1.5">
          {manifest.capabilities.map((cap) => (
            <Pill key={cap.id} tone="info">
              开放能力: {cap.id}
            </Pill>
          ))}
        </div>
      )}
      {CustomPane && (
        <div className="rounded-xl border border-hairline bg-canvas p-4">
          <CustomPane ctx={ctx} />
        </div>
      )}
      {schema.length > 0 && (
        <div className="space-y-3 rounded-xl border border-hairline bg-canvas p-4">
          {schema.map((field) => {
            const cur = vals[field.key] ?? field.default ?? ''
            const draftKey = field.key
            const inputVal = drafts[draftKey] !== undefined ? drafts[draftKey] : String(cur)
            return (
              <div key={field.key} className="flex items-center justify-between gap-3">
                <div>
                  <div className="font-medium text-ink">{field.label}</div>
                  {field.description && <div className="text-[11.5px] text-muted">{field.description}</div>}
                </div>
                {field.type === 'boolean' ? (
                  <Switch checked={Boolean(cur)} label={field.label} onChange={(next) => void persist({ ...vals, [field.key]: next })} />
                ) : field.type === 'select' ? (
                  <select className="ui-select w-40" value={String(cur)} onChange={(e) => void persist({ ...vals, [field.key]: e.target.value })}>
                    {(field.options || []).map((opt) => (
                      <option key={opt.value} value={opt.value}>
                        {opt.label}
                      </option>
                    ))}
                  </select>
                ) : (
                  <input
                    className="ui-input w-40"
                    type={field.type === 'number' ? 'number' : field.type === 'secret' ? 'password' : 'text'}
                    value={inputVal}
                    onChange={(e) => {
                      const raw = e.target.value
                      setDrafts((d) => ({ ...d, [draftKey]: raw }))
                    }}
                    onBlur={() => {
                      const raw = drafts[draftKey]
                      if (raw === undefined) return
                      setDrafts((d) => {
                        const next = { ...d }
                        delete next[draftKey]
                        return next
                      })
                      let finalVal: any = raw
                      if (field.type === 'number') {
                        if (raw.trim() === '') finalVal = field.default ?? 0
                        else {
                          const parsed = Number(raw)
                          if (!Number.isFinite(parsed)) {
                            ui.toast({ tone: 'warn', message: `${field.label} 请输入有效数字` })
                            return
                          }
                          finalVal = parsed
                        }
                      }
                      if (finalVal === cur) return
                      void persist({ ...vals, [field.key]: finalVal })
                    }}
                  />
                )}
              </div>
            )
          })}
        </div>
      )}
      {!CustomPane && schema.length === 0 && <div className="text-[13px] text-muted">该模块没有可设置的项目。</div>}
    </div>
  )
}
