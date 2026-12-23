import { useState, type ReactNode } from 'react'
import { Loader2, Lock } from 'lucide-react'
import { shellFrame } from '../layout/frame'

/** Lock screen while the session is unauthenticated (or the first-login setup token is required). */
export function LockScreen({ appName, setup, setupHint, onLogin }: { appName: string; setup: boolean; setupHint?: ReactNode; onLogin: (password: string) => Promise<void> }) {
  const Logo = shellFrame().Logo
  const [loginPwd, setLoginPwd] = useState('')
  const [loggingIn, setLoggingIn] = useState(false)
  const [loginErr, setLoginErr] = useState('')

  const handleLogin = async (e: React.FormEvent) => {
    e.preventDefault()
    setLoggingIn(true)
    setLoginErr('')
    try {
      await onLogin(loginPwd)
      setLoginPwd('')
    } catch (err: any) {
      setLoginErr(err.message || '口令验证失败')
    } finally {
      setLoggingIn(false)
    }
  }

  return (
    <div data-tauri-drag-region className="ui-page-canvas flex h-[100dvh] w-full items-center justify-center overflow-y-auto p-4 pb-[calc(1rem+env(safe-area-inset-bottom))] pt-[calc(1rem+env(safe-area-inset-top))]">
      <form data-no-drag onSubmit={handleLogin} className="ui-enter ui-glass-menu w-full max-w-[376px] rounded-2xl border border-hairline p-5 shadow-2xl sm:p-7">
        <div className="mb-6 flex items-center gap-3.5">
          <Logo size={40} className="shrink-0 shadow-sm" />
          <div>
            <div className="text-[16px] font-semibold tracking-[-0.015em] text-ink">{setup ? `初始化 ${appName}` : `${appName} 已锁定`}</div>
            <div className="text-[12px] text-muted">{setup ? '首次访问，请输入服务器日志中的初始化令牌' : '输入面板访问口令以继续'}</div>
          </div>
        </div>
        <label className="ui-label" htmlFor="login-pwd">
          {setup ? '初始化令牌' : '访问口令'}
        </label>
        {setup && setupHint && <p className="mb-2 text-[12px] leading-relaxed text-muted">{setupHint}</p>}
        <div className="relative">
          <Lock className="pointer-events-none absolute left-3 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted-soft" />
          <input
            id="login-pwd"
            autoFocus
            required
            type="password"
            value={loginPwd}
            onChange={(e) => setLoginPwd(e.target.value)}
            aria-invalid={Boolean(loginErr)}
            className="ui-input pl-8"
          />
        </div>
        <div className="mt-1.5 min-h-[18px] text-[12px] text-tone-error" role="alert">
          {loginErr}
        </div>
        <button type="submit" disabled={loggingIn || !loginPwd.trim()} className="ui-btn ui-btn-primary ui-btn-lg mt-3 w-full">
          {loggingIn && <Loader2 className="h-3.5 w-3.5 animate-spin" />}
          解锁
        </button>
      </form>
    </div>
  )
}
