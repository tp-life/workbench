import { useEffect, useState } from 'react'
import { Code2, ExternalLink, Loader2, Plug, Puzzle } from 'lucide-react'
import { PaneSaveBar, Pill, Switch } from '@workbench/ui'
import { PluginMount } from '../plugins/PluginMount'
import { ensurePluginActivated } from '../plugins/runtime'
import { extKey, isConnector, usePlugins } from '../plugins/store'
import type { PluginInfo, SettingField } from '../plugins/types'
import { useShellChrome } from '../services/chrome'
import { shellApi as api } from '../services/host'
import { emitSettingsChanged, extensionSettingsTab } from '../services/settingsBus'

/*
 * Settings of one enabled plugin or trusted dynamic connector (「扩展与连接器设置」): the manifest's
 * settings_schema (secrets masked; connectors proxy to their upstream settings_path) plus the
 * plugin's own registerSettings view.
 */

interface SettingsPayload {
  schema: SettingField[]
  values: Record<string, unknown>
  secrets_set: string[]
  readonly?: boolean
}

export function ExtensionSettingsPane({
  plugin: p,
  onNotify,
}: {
  plugin: PluginInfo
  onNotify: (msg: string, isError?: boolean) => void
}) {
  const { openConnectors } = useShellChrome()
  const { runtime } = usePlugins()
  const conn = isConnector(p)
  const customMount = runtime[p.id]?.settings
  const endpoint = conn
    ? `/api/connectors/dynamic/${encodeURIComponent(p.id)}/settings`
    : `/api/plugins/${encodeURIComponent(p.id)}/settings`

  const [data, setData] = useState<SettingsPayload | null>(null)
  const [draft, setDraft] = useState<Record<string, unknown>>({})
  const [loading, setLoading] = useState(false)
  const [saving, setSaving] = useState(false)
  const [loadErr, setLoadErr] = useState<string | null>(null)

  useEffect(() => {
    void ensurePluginActivated(p.id, `onPage:${p.id}`)
  }, [p.id])

  useEffect(() => {
    const declaredSchema = p.manifest?.settings_schema || []
    if (declaredSchema.length === 0) {
      setData({ schema: [], values: {}, secrets_set: [] })
      setDraft({})
      setLoadErr(null)
      return
    }
    setLoading(true)
    setLoadErr(null)
    api<SettingsPayload>(endpoint)
      .then((res) => {
        setData(res)
        setDraft(res.values || {})
      })
      .catch((e: any) => {
        setLoadErr(e.message || '读取扩展设置失败')
      })
      .finally(() => setLoading(false))
  }, [p.id, endpoint, p.manifest?.settings_schema])

  const schema = data?.schema || p.manifest?.settings_schema || []
  const readonly = !!data?.readonly || (conn && !p.connector?.settings_path)

  const save = async () => {
    if (readonly) return
    setSaving(true)
    try {
      const updated = await api<SettingsPayload>(endpoint, {
        method: 'PUT',
        body: JSON.stringify({ values: draft }),
      })
      setData(updated)
      setDraft(updated.values || {})
      emitSettingsChanged(extensionSettingsTab(p.id))
      onNotify(`已保存「${p.name}」设置`)
    } catch (e: any) {
      onNotify(e.message || '保存设置失败', true)
    } finally {
      setSaving(false)
    }
  }

  return (
    <div className="space-y-4 text-[13px]">
      <div className="flex flex-wrap items-center justify-between gap-2 rounded-xl border border-hairline-soft bg-surface p-3.5">
        <div className="flex items-center gap-2">
          {conn ? <Plug className="h-4 w-4 text-tone-info" /> : <Puzzle className="h-4 w-4 text-primary" />}
          <div>
            <div className="flex items-center gap-2 font-medium text-ink">
              <span>{p.name}</span>
              {p.version && <span className="font-mono text-[11.5px] text-muted">v{p.version}</span>}
              <Pill tone={conn ? 'info' : 'neutral'}>{conn ? '动态外部连接器' : '前端插件'}</Pill>
            </div>
            <div className="mt-0.5 text-[12px] text-muted">
              {conn
                ? p.connector?.settings_path
                  ? `通过宿主同源代理读写上游配置接口 ${p.connector.settings_path}（自动注入连接器认证头并掩码保护密钥）`
                  : '该连接器声明了配置项，但未提供可写入的 settings_path'
                : '配置项加密保存在插件专属命名空间，并随「前端插件」模块自动多端同步'}
            </div>
          </div>
        </div>
        <button type="button" onClick={() => openConnectors(extKey(p))} className="ui-btn h-7 px-2.5 text-[12px]">
          <ExternalLink className="h-3.5 w-3.5" />
          在扩展中心管理权限
        </button>
      </div>

      {loading && (
        <div className="flex h-28 items-center justify-center text-muted">
          <Loader2 className="h-4 w-4 animate-spin" />
        </div>
      )}

      {loadErr && (
        <div className="rounded-xl border border-tone-error-line bg-tone-error-soft px-3.5 py-2.5 text-[12.5px] text-tone-error">
          {loadErr}
        </div>
      )}

      {!loading && schema.length > 0 && (
        <div className="space-y-3.5 rounded-xl border border-hairline bg-canvas p-4">
          {schema.map((f) => (
            <DeclarativeFieldInput
              key={f.key}
              field={f}
              value={draft[f.key]}
              disabled={readonly || saving}
              secretSet={(data?.secrets_set || []).includes(f.key)}
              onChange={(v) => setDraft((prev) => ({ ...prev, [f.key]: v }))}
            />
          ))}
        </div>
      )}

      {customMount && p.enabled && (
        <div className="rounded-xl border border-hairline bg-canvas p-4">
          <div className="mb-2.5 flex items-center gap-1.5 text-[12px] font-medium text-muted">
            <Code2 className="h-3.5 w-3.5" />
            {conn ? '连接器自定义设置视图' : '插件自定义设置视图'}
          </div>
          <PluginMount plugin={p} mount={customMount} label={`${p.name} 自定义设置`} />
        </div>
      )}

      {!loading && schema.length === 0 && !customMount && (
        <div className="rounded-xl border border-hairline bg-canvas px-4 py-8 text-center text-[12.5px] text-muted">
          该扩展暂未声明可配置项。
        </div>
      )}

      {schema.length > 0 && !readonly && <PaneSaveBar saving={saving} onSave={save} />}
    </div>
  )
}

function DeclarativeFieldInput({
  field: f,
  value,
  secretSet,
  disabled,
  onChange,
}: {
  field: SettingField
  value: unknown
  secretSet: boolean
  disabled?: boolean
  onChange: (v: unknown) => void
}) {
  const inputId = `ext-setting-${f.key}`
  const desc = f.description ? <p className="mt-1 text-[11.5px] text-muted">{f.description}</p> : null
  if (f.type === 'boolean') {
    return (
      <div className="flex items-start justify-between gap-3">
        <div>
          <div className="text-[13px] font-medium text-ink">{f.label}</div>
          {desc}
        </div>
        <Switch checked={!!value} disabled={disabled} label={f.label} onChange={onChange} />
      </div>
    )
  }
  return (
    <div>
      <label className="ui-label" htmlFor={inputId}>
        {f.label}
      </label>
      {f.type === 'select' ? (
        <select
          id={inputId}
          disabled={disabled}
          className="ui-select"
          value={String(value ?? '')}
          onChange={(e) => onChange(e.target.value)}
        >
          {(f.options || []).map((o) => (
            <option key={o.value} value={o.value}>
              {o.label}
            </option>
          ))}
        </select>
      ) : (
        <input
          id={inputId}
          disabled={disabled}
          className={`ui-input ${f.type === 'secret' ? 'font-mono' : ''}`}
          type={f.type === 'number' ? 'number' : f.type === 'secret' ? 'password' : 'text'}
          min={f.min}
          max={f.max}
          value={value === undefined || value === null ? '' : String(value)}
          placeholder={f.type === 'secret' && secretSet ? '已保存（留空则保持不变）' : f.placeholder}
          autoComplete={f.type === 'secret' ? 'new-password' : undefined}
          onChange={(e) => onChange(f.type === 'number' ? (e.target.value === '' ? null : Number(e.target.value)) : e.target.value)}
        />
      )}
      {desc}
    </div>
  )
}
