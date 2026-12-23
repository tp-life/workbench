import { useCallback, useEffect, useMemo, useState, type ComponentType, type ReactNode } from 'react'
import { Dialog, Pill, Segmented, Switch } from '@workbench/ui'
import type { BrandPayload, LiveEventClient, WorkbenchModuleContext, WorkbenchModuleUI } from '@workbench/sdk'
import type { WorkbenchBrokerRuntime } from '../broker'
import { CapabilityBusPanel } from '../CapabilityBusPanel'
import { SyncSettingsPane } from '../SyncSettingsPane'
import { AISettingsPane } from '../AISettingsPane'
import { APITokensPane } from '../APITokensPane'
import { ModuleDataPane } from '../ModuleDataPane'
import { ExtensionsPane } from '../plugins/kernelBridge'
import { useShellChrome } from '../services/chrome'
import { shellApi } from '../services/host'
import { useHostUI } from '../services/hostUI'

/*
 * The kernel's settings center (theme, panel password, module switches and settings, AI, tokens,
 * module data, sync, extensions, the capability bus, distribution tabs). A distribution can replace
 * it (WorkbenchShellOptions.SettingsCenter); docs/plans/shell-convergence.md C6 merges the two.
 */

/** An extra page in the settings center, contributed by the host distribution. */
export interface SettingsTab {
  id: string
  label: string
  /** Dialog width while this tab is open (default 700). */
  maxWidth?: number
  render: (ctx: { close: () => void; notify: (msg: string, isError?: boolean) => void }) => ReactNode
}

/** What the shell passes to its settings center. */
export interface SettingsCenterProps {
  open: boolean
  initialTab: string
  /** A section / action to focus (e.g. a sync conflict, the panel password). */
  focusAction?: string
  onFocusHandled?: () => void
  authStatus: any | null
  onClose: () => void
  /** Settings that affect the session changed (re-check authentication). */
  onUpdated: () => void
  onNotify: (msg: string, opts?: any) => void
}

export interface KernelSettingsEnv {
  brand: BrandPayload
  modules: WorkbenchModuleUI[]
  broker: WorkbenchBrokerRuntime
  extraTabs: SettingsTab[]
  extensions: boolean
  events: LiveEventClient
  makeContext: (moduleId: string) => WorkbenchModuleContext
}

interface BackendSettingField {
  key: string
  type: 'text' | 'secret' | 'number' | 'boolean' | 'select'
  label: string
  description?: string
  default?: any
  options?: { value: string; label: string }[]
}

interface BackendManifest {
  id: string
  title: string
  description?: string
  kind: string
  enabled: boolean
  settings_schema?: BackendSettingField[]
  capabilities?: { id: string; title: string; effect?: string }[]
}

export function KernelSettingsCenter({ open, initialTab, focusAction, onFocusHandled, onClose, env }: SettingsCenterProps & { env: KernelSettingsEnv }) {
  const ui = useHostUI()
  const { theme, setTheme } = useShellChrome()
  const { brand, extraTabs: extraSettingsTabs, events: eventsClient } = env
  const hasExtensions = env.extensions
  const [settingsTab, setSettingsTab] = useState(initialTab || 'general')
  const [syncFocusRef, setSyncFocusRef] = useState<string | undefined>(focusAction)
  const [manifests, setManifests] = useState<BackendManifest[]>([])
  const [moduleSettings, setModuleSettings] = useState<Record<string, Record<string, any>>>({})
  const [settingsDrafts, setSettingsDrafts] = useState<Record<string, string>>({})
  const [newPassword, setNewPassword] = useState('')

  useEffect(() => {
    if (!open) return
    setSettingsTab(initialTab || 'general')
    setSyncFocusRef(focusAction || undefined)
  }, [open, initialTab, focusAction])

  const refresh = useCallback(async () => {
    const [mods, settings] = await Promise.all([
      shellApi<{ manifests?: BackendManifest[] }>('/api/modules').catch(() => ({ manifests: [] as BackendManifest[] })),
      shellApi<{ module_settings?: Record<string, Record<string, any>> }>('/api/settings').catch(() => ({ module_settings: {} })),
    ])
    setManifests(mods.manifests || [])
    setModuleSettings(settings.module_settings || {})
  }, [])
  useEffect(() => {
    if (open) void refresh()
  }, [open, refresh])

  const uiModuleMap = useMemo(() => new Map(env.modules.map((m) => [m.id, m])), [env.modules])
  const hasSyncModule = manifests.some((m) => m.id === 'sync' && m.enabled)
  const hasAI = manifests.some((m) => m.id === 'ai' && m.enabled)

  const toggleModuleEnabled = async (id: string, enabled: boolean) => {
    try {
      await shellApi(`/api/modules/${encodeURIComponent(id)}/toggle`, {
        method: 'PUT',
        body: JSON.stringify({ enabled }),
      })
      ui.toast({ tone: 'ok', message: `${enabled ? '已启用' : '已停用'}模块 ${id}` })
      await refresh()
    } catch (err: any) {
      ui.toast({ tone: 'error', message: err.message })
    }
  }

  return (
  <Dialog
    open={open}
    title={`${brand.app_name} · 统一设置中心`}
    subtitle="宿主外观、安全访问口令、模块热插拔开关、多端同步与能力总线拓扑"
    onClose={onClose}
    maxWidth={settingsTab === 'sync' ? 840 : settingsTab === 'extensions' ? 980 : extraSettingsTabs.find((t) => t.id === settingsTab)?.maxWidth || 700}
  >
    <div style={{ display: 'flex', flexDirection: 'column', gap: 18 }}>
      <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', overflowX: 'auto' }}>
        <Segmented<string>
          value={settingsTab}
          onChange={setSettingsTab}
          options={[
            { value: 'general', label: '通用与模块' },
            ...(hasAI ? [{ value: 'ai', label: 'AI 模型' }] : []),
            { value: 'tokens', label: '接入令牌' },
            { value: 'data', label: '模块数据' },
            ...(hasSyncModule ? [{ value: 'sync', label: '同步与备份' }] : []),
            ...(hasExtensions ? [{ value: 'extensions', label: '扩展' }] : []),
            ...extraSettingsTabs.map((t) => ({ value: t.id, label: t.label })),
          ]}
        />
      </div>

      {extraSettingsTabs.some((t) => t.id === settingsTab) ? (
        extraSettingsTabs
          .find((t) => t.id === settingsTab)!
          .render({
            close: onClose,
            notify: (message, isError) => ui.toast({ tone: isError ? 'error' : 'ok', message }),
          })
      ) : settingsTab === 'extensions' && hasExtensions ? (
        <ExtensionsPane notify={(message, isError) => ui.toast({ tone: isError ? 'error' : 'ok', message })} />
      ) : settingsTab === 'data' ? (
        <ModuleDataPane moduleTitle={(id) => manifests.find((m) => m.id === id)?.title} />
      ) : settingsTab === 'tokens' ? (
        <APITokensPane
          onNotify={(message, isError) => ui.toast({ tone: isError ? 'error' : 'ok', message })}
          confirm={async (o) =>
            (await ui.confirm({ title: o.title, description: o.description || '', confirmLabel: o.confirmLabel, tone: o.danger ? 'danger' : 'primary' })).confirmed
          }
        />
      ) : settingsTab === 'ai' && hasAI ? (
        <AISettingsPane
          events={eventsClient}
          onNotify={(message, isError) => ui.toast({ tone: isError ? 'error' : 'ok', message })}
          confirm={async (o) =>
            (await ui.confirm({ title: o.title, description: o.description || '', confirmLabel: o.confirmLabel, tone: o.danger ? 'danger' : 'primary' })).confirmed
          }
        />
      ) : settingsTab === 'sync' && hasSyncModule ? (
        <SyncSettingsPane
          open={open && settingsTab === 'sync'}
          events={eventsClient}
          focusRef={syncFocusRef || undefined}
          onFocusHandled={() => { setSyncFocusRef(undefined); onFocusHandled?.() }}
          onNotify={(message, isError) => ui.toast({ tone: isError ? 'error' : 'ok', message })}
        />
      ) : (
        <div style={{ display: 'flex', flexDirection: 'column', gap: 20 }}>
      {/* Section 1: Theme */}
      <section>
        <div style={{ fontSize: 14, fontWeight: 600, marginBottom: 8 }}>1. 视觉外观与主题令牌</div>
        <div style={{ display: 'flex', gap: 8 }}>
          {(['system', 'light', 'dark'] as const).map((m) => (
            <button
              key={m}
              type="button"
              className={`ui-btn ${theme === m ? 'ui-btn-primary' : ''}`}
              onClick={() => setTheme(m)}
            >
              {m === 'system' ? '跟随系统' : m === 'light' ? '浅色模式' : '深色模式'}
            </button>
          ))}
        </div>
      </section>

      {/* Section 2: Security Password */}
      <section style={{ borderTop: '1px solid var(--color-hairline)', paddingTop: 16 }}>
        <div style={{ fontSize: 14, fontWeight: 600, marginBottom: 6 }}>2. 面板访问口令</div>
        <div style={{ fontSize: 12.5, color: 'var(--color-muted)', marginBottom: 10 }}>
          会话 Cookie 独立隔离为 <code className="font-mono">{brand.session_cookie}</code>，不会与同机其他基于 Workbench 构建的应用串号。
        </div>
        <div style={{ display: 'flex', gap: 8 }}>
          <input
            type="password"
            className="ui-input"
            placeholder="输入新访问口令（留空不修改）"
            value={newPassword}
            onChange={(e) => setNewPassword(e.target.value)}
          />
          <button
            type="button"
            className="ui-btn ui-btn-primary"
            disabled={!newPassword.trim()}
            onClick={async () => {
              try {
                await shellApi('/api/settings', {
                  method: 'PUT',
                  body: JSON.stringify({ new_password: newPassword.trim() }),
                })
                setNewPassword('')
                ui.toast({ tone: 'ok', message: '访问口令已更新' })
              } catch (err: any) {
                ui.toast({ tone: 'error', message: err.message })
              }
            }}
          >
            更新口令
          </button>
        </div>
      </section>

      {/* Section 3: Module Toggles & Schema-Driven / Custom Module Settings */}
      <section style={{ borderTop: '1px solid var(--color-hairline)', paddingTop: 16 }}>
        <div style={{ fontSize: 14, fontWeight: 600, marginBottom: 10 }}>3. 已接入功能模块与能力管理</div>
        {manifests.filter((m) => m.kind !== 'system').length === 0 ? (
          <div style={{ fontSize: 13, color: 'var(--color-muted)' }}>当前为空壳宿主（未挂载外部业务模块）。</div>
        ) : (
          <div style={{ display: 'flex', flexDirection: 'column', gap: 12 }}>
            {manifests.filter((m) => m.kind !== 'system').map((man) => {
              const vals = moduleSettings[man.id] || {}
              const CustomSettings = uiModuleMap.get(man.id)?.SettingsPane
              return (
                <div
                  key={man.id}
                  style={{
                    padding: '12px 14px',
                    borderRadius: 'var(--radius-lg)',
                    background: 'var(--color-surface)',
                    border: '1px solid var(--color-hairline)',
                  }}
                >
                  <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 12 }}>
                    <div>
                      <div style={{ fontSize: 14, fontWeight: 600 }}>
                        {man.title}{' '}
                        <span className="font-mono" style={{ fontSize: 11.5, color: 'var(--color-muted)' }}>
                          ({man.id})
                        </span>
                      </div>
                      {man.description && (
                        <div style={{ fontSize: 12.5, color: 'var(--color-muted)', marginTop: 2 }}>
                          {man.description}
                        </div>
                      )}
                      {man.capabilities && man.capabilities.length > 0 && (
                        <div style={{ display: 'flex', gap: 6, flexWrap: 'wrap', marginTop: 6 }}>
                          {man.capabilities.map((cap) => (
                            <Pill key={cap.id} tone="info" label={`开放能力: ${cap.id}`} />
                          ))}
                        </div>
                      )}
                    </div>
                    <Switch
                      checked={man.enabled}
                      label={`启用模块 ${man.title}`}
                      onChange={(next) => void toggleModuleEnabled(man.id, next)}
                    />
                  </div>

                  {man.enabled && CustomSettings && (
                    <div style={{ marginTop: 14, paddingTop: 14, borderTop: '1px dashed var(--color-hairline)' }}>
                      <CustomSettings ctx={env.makeContext(man.id)} />
                    </div>
                  )}

                  {man.enabled && man.settings_schema && man.settings_schema.length > 0 && (
                    <div
                      style={{
                        marginTop: 12,
                        paddingTop: 12,
                        borderTop: '1px dashed var(--color-hairline)',
                        display: 'flex',
                        flexDirection: 'column',
                        gap: 10,
                      }}
                    >
                      {man.settings_schema.map((field) => {
                        const curVal = vals[field.key] ?? field.default ?? ''
                        const draftKey = `${man.id}:${field.key}`
                        const inputVal = settingsDrafts[draftKey] !== undefined ? settingsDrafts[draftKey] : String(curVal)
                        const persistNextVals = async (nextVals: Record<string, any>) => {
                          setModuleSettings((p) => ({ ...p, [man.id]: nextVals }))
                          try {
                            await shellApi('/api/settings', {
                              method: 'PUT',
                              body: JSON.stringify({ module_id: man.id, values: nextVals }),
                            })
                            ui.toast({ tone: 'ok', message: `已保存 ${man.title} 配置` })
                          } catch (err: any) {
                            ui.toast({ tone: 'error', message: err?.message || `保存 ${man.title} 配置失败` })
                          }
                        }
                        return (
                          <div
                            key={field.key}
                            style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: 12 }}
                          >
                            <div>
                              <div style={{ fontSize: 13, fontWeight: 500 }}>{field.label}</div>
                              {field.description && (
                                <div style={{ fontSize: 11.5, color: 'var(--color-muted)' }}>{field.description}</div>
                              )}
                            </div>
                            {field.type === 'boolean' ? (
                              <Switch
                                checked={Boolean(curVal)}
                                label={field.label}
                                onChange={(next) => {
                                  void persistNextVals({ ...vals, [field.key]: next })
                                }}
                              />
                            ) : field.type === 'select' ? (
                              <select
                                className="ui-select"
                                style={{ width: 160 }}
                                value={String(curVal)}
                                onChange={(e) => {
                                  void persistNextVals({ ...vals, [field.key]: e.target.value })
                                }}
                              >
                                {(field.options || []).map((opt) => (
                                  <option key={opt.value} value={opt.value}>
                                    {opt.label}
                                  </option>
                                ))}
                              </select>
                            ) : (
                              <input
                                className="ui-input"
                                style={{ width: 140 }}
                                type={field.type === 'number' ? 'number' : field.type === 'secret' ? 'password' : 'text'}
                                value={inputVal}
                                onChange={(e) => {
                                  const raw = e.target.value
                                  setSettingsDrafts((d) => ({ ...d, [draftKey]: raw }))
                                }}
                                onBlur={() => {
                                  const raw = settingsDrafts[draftKey]
                                  if (raw === undefined) return
                                  setSettingsDrafts((d) => {
                                    const next = { ...d }
                                    delete next[draftKey]
                                    return next
                                  })
                                  let finalVal: any = raw
                                  if (field.type === 'number') {
                                    if (raw.trim() === '') {
                                      finalVal = field.default ?? 0
                                    } else {
                                      const parsed = Number(raw)
                                      if (!Number.isFinite(parsed)) {
                                        ui.toast({ tone: 'warn', message: `${field.label} 请输入有效数字` })
                                        return
                                      }
                                      finalVal = parsed
                                    }
                                  }
                                  if (finalVal === curVal) return
                                  void persistNextVals({ ...vals, [field.key]: finalVal })
                                }}
                              />
                            )}
                          </div>
                        )
                      })}
                    </div>
                  )}
                </div>
              )
            })}
          </div>
        )}
      </section>

      {/* Section 4: Live Capability & Slot Bus Topology */}
      <section style={{ borderTop: '1px solid var(--color-hairline)', paddingTop: 16 }}>
        <div style={{ fontSize: 14, fontWeight: 600, marginBottom: 6 }}>4. 模块能力与插槽总线实时拓扑</div>
        <div style={{ fontSize: 12.5, color: 'var(--color-muted)', marginBottom: 12 }}>
          实时映射所有已激活模块注册的版本化能力、四重防越权门控状态、插槽注入数及累计跨模块调用计数。
        </div>
        <CapabilityBusPanel runtime={env.broker} />
      </section>
        </div>
      )}
    </div>
  </Dialog>
  )
}

export type KernelSettingsCenterComponent = ComponentType<SettingsCenterProps>
