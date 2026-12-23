import { useEffect, useRef, useState, type FormEvent } from 'react'
import { Clock, Loader2, Lock, LogOut, Palette } from 'lucide-react'
import { Segmented } from '@workbench/ui'
import { useShellChrome } from '../services/chrome'
import { useHostInfo } from '../services/features'
import { shellApi } from '../services/host'
import { emitSettingsChanged } from '../services/settingsBus'
import type { ThemePreference } from '../theme'
import type { PanelPasswordApi, SettingsPaneProps } from './types'

/** Default panel password endpoint (kernel core: PUT /api/settings { new_password }, empty clears). */
export const kernelPasswordApi: PanelPasswordApi = {
  save: async (password) => {
    await shellApi('/api/settings', { method: 'PUT', body: JSON.stringify({ new_password: password }) })
  },
  clear: async () => {
    await shellApi('/api/settings', { method: 'PUT', body: JSON.stringify({ new_password: '' }) })
  },
}

/**
 * Warns when the browser's time zone differs from the server's: reminders, "today" and weekly
 * summaries follow the server process zone (TZ). Nothing is stored; the fix is TZ in the service unit.
 */
function TimezoneNotice({ appName }: { appName: string }) {
  const host = useHostInfo()
  if (!host || typeof host.tz_offset_minute !== 'number') return null
  const browserOffset = -new Date().getTimezoneOffset()
  if (browserOffset === host.tz_offset_minute) return null
  const browserTz = Intl.DateTimeFormat().resolvedOptions().timeZone || ''
  const fmt = (m: number) => `UTC${m >= 0 ? '+' : '-'}${String(Math.floor(Math.abs(m) / 60)).padStart(2, '0')}:${String(Math.abs(m) % 60).padStart(2, '0')}`
  return (
    <div className="space-y-1 rounded-xl border border-tone-warn-line bg-tone-warn-soft p-3.5 text-[12px] text-tone-warn">
      <div className="flex items-center gap-1.5 font-medium">
        <Clock className="h-3.5 w-3.5" />
        服务器时区与当前浏览器不一致
      </div>
      <div className="text-body">
        {host.hostname || '服务器'} 使用 {host.tz}（{fmt(host.tz_offset_minute)}），浏览器为 {browserTz}（{fmt(browserOffset)}）。日程提醒、「今天」与周报按服务器时区计算。
        请在服务器的服务配置中设置 <code className="rounded bg-canvas px-1 py-0.5 font-mono text-[11px]">TZ={browserTz || 'Asia/Shanghai'}</code> 后重启 {appName}。
      </div>
    </div>
  )
}

/** The general tab: theme, panel password, the server time zone check, then the distribution's cards. */
export function GeneralPane(props: SettingsPaneProps & { password: PanelPasswordApi; appName: string; sections: React.ComponentType<SettingsPaneProps>[] }) {
  const { authStatus, onNotify, onUpdated, onClose, password, appName, sections, focusAction, onFocusHandled } = props
  const { theme, setTheme } = useShellChrome()
  const [newPassword, setNewPassword] = useState('')
  const [saving, setSaving] = useState(false)
  const inputRef = useRef<HTMLInputElement | null>(null)

  // First login on a fresh server lands here with the password field focused.
  useEffect(() => {
    if (focusAction !== 'panel-password') return
    inputRef.current?.focus()
    onFocusHandled()
  }, [focusAction, onFocusHandled])

  const authRequired = authStatus?.auth_required ?? authStatus?.require_auth
  const mandatory = authStatus?.password_mandatory ?? authStatus?.require_auth

  const savePassword = async (e: FormEvent) => {
    e.preventDefault()
    if (!newPassword.trim()) return
    setSaving(true)
    try {
      await password.save(newPassword.trim())
      onNotify('面板访问口令已更新')
      setNewPassword('')
      emitSettingsChanged('panel')
      onUpdated()
    } catch (err: any) {
      onNotify(err.message, true)
    } finally {
      setSaving(false)
    }
  }

  const clearPassword = async () => {
    if (!password.clear) return
    setSaving(true)
    try {
      await password.clear()
      onNotify('已关闭面板口令保护')
      emitSettingsChanged('panel')
      onUpdated()
    } catch (err: any) {
      onNotify(err.message, true)
    } finally {
      setSaving(false)
    }
  }

  const logout = async () => {
    await shellApi('/api/auth/logout', { method: 'POST' }).catch(() => {})
    onUpdated()
    onClose()
  }

  return (
    <div className="space-y-4 text-xs">
      <div className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-hairline-soft bg-surface p-3.5">
        <div>
          <div className="flex items-center gap-1.5 font-medium text-ink">
            <Palette className="h-3.5 w-3.5 text-primary" />
            外观主题
          </div>
          <div className="mt-0.5 text-[12px] text-muted">支持跟随系统自动切换或手动指定</div>
        </div>
        <Segmented<ThemePreference>
          value={theme}
          onChange={setTheme}
          options={[
            { value: 'system', label: '跟随系统' },
            { value: 'light', label: '浅色' },
            { value: 'dark', label: '深色' },
          ]}
        />
      </div>

      <form onSubmit={savePassword} className="space-y-2.5 rounded-xl border border-hairline-soft bg-surface p-3.5">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex items-center gap-1.5 font-medium text-ink">
            <Lock className="h-3.5 w-3.5 text-tone-info" />
            面板访问口令保护
          </div>
          <span className={`rounded-full px-2 py-0.5 text-[11px] font-medium ${authRequired ? 'bg-tone-ok-soft text-tone-ok' : 'bg-surface-strong text-muted'}`}>
            {authStatus?.setup_required
              ? '待设置口令（当前为初始化令牌登录）'
              : authStatus?.env_token_enabled
              ? `已由 ${password.envTokenName || '环境变量令牌'} 启用`
              : authStatus?.password_enabled
              ? '已启用口令锁'
              : '未设口令（仅限本机同源访问）'}
          </span>
        </div>
        <div>
          <label className="ui-label">
            {authStatus?.password_enabled
              ? '修改访问口令（留空保持原口令不变）'
              : mandatory
              ? '设置面板访问口令（服务器模式必填，bcrypt 哈希存储）'
              : '设置面板访问口令（可选，bcrypt 哈希存储）'}
          </label>
          <div className="flex flex-wrap items-center gap-2">
            <input
              ref={inputRef}
              type="password"
              value={newPassword}
              onChange={(e) => setNewPassword(e.target.value)}
              placeholder="设置后打开面板需输入口令解锁"
              className="ui-input max-w-xs flex-1"
            />
            <button type="submit" disabled={saving || !newPassword.trim()} className="ui-btn ui-btn-primary">
              {saving && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
              保存口令
            </button>
          </div>
        </div>
        <div className="flex flex-wrap items-center justify-between gap-2 text-[12px] text-muted">
          <span>已默认开启严格同源校验（拦截一切第三方网页跨站请求与 WebSocket 劫持）</span>
          <div className="flex items-center gap-3">
            {authStatus?.password_enabled && !mandatory && password.clear && (
              <button type="button" disabled={saving} onClick={clearPassword} className="text-tone-error hover:underline">
                清除口令
              </button>
            )}
            {authRequired && (
              <button type="button" onClick={logout} className="inline-flex items-center gap-1 text-tone-warn hover:underline">
                <LogOut className="h-3 w-3" /> 立即锁定面板
              </button>
            )}
          </div>
        </div>
      </form>

      <TimezoneNotice appName={appName} />
      {sections.map((S, i) => (
        <S key={i} {...props} />
      ))}
    </div>
  )
}
