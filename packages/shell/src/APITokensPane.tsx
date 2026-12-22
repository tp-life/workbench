import { useCallback, useEffect, useState } from 'react'
import { Check, Copy, KeyRound, Loader2, Plus, Trash2 } from 'lucide-react'
import { Field, Notice } from '@workbench/ui'

/** A stored scoped API token (the plaintext is shown only once, at creation). */
export interface APIToken {
  id: string
  name: string
  hint: string
  scopes: string[]
  created_at: string
  last_used_at?: string
}

/** A grantable scope declared by a module or the host (GET /api/api-tokens/scopes). */
export interface APITokenScope {
  id: string
  title: string
  description?: string
  extension_default?: boolean
}

async function tokenFetch<T>(path: string, init?: RequestInit): Promise<T> {
  const res = await fetch(path, { credentials: 'same-origin', headers: { 'Content-Type': 'application/json' }, ...init })
  const text = await res.text()
  let data: any = null
  try {
    data = text ? JSON.parse(text) : null
  } catch {
    // non-JSON body
  }
  if (!res.ok) throw new Error((data && data.error) || text || `HTTP ${res.status}`)
  return data as T
}

/** Client for the kernel /api/api-tokens routes. */
export const tokenApi = {
  list: () => tokenFetch<{ tokens: APIToken[] }>('/api/api-tokens').then((r) => r.tokens || []),
  scopes: () => tokenFetch<{ scopes: APITokenScope[]; extension_scopes?: string[]; prefix: string }>('/api/api-tokens/scopes'),
  create: (name: string, scopes: string[]) =>
    tokenFetch<{ token: APIToken; secret: string }>('/api/api-tokens', { method: 'POST', body: JSON.stringify({ name, scopes }) }),
  revoke: (id: string) => tokenFetch<{ ok: boolean }>(`/api/api-tokens/${encodeURIComponent(id)}`, { method: 'DELETE' }),
}

export interface APITokensPaneProps {
  onNotify: (msg: string, isError?: boolean) => void
  /** Confirmation dialog for revoking; defaults to window.confirm. */
  confirm?: (opts: { title: string; description?: string; confirmLabel?: string; danger?: boolean }) => Promise<boolean>
  /** Labels scopes the registry does not describe (e.g. family members such as "inbound:<slug>"). */
  scopeLabel?: (scope: string) => string | undefined
}

function fmtTime(s?: string): string {
  if (!s) return '从未使用'
  const d = new Date(s)
  return Number.isNaN(d.getTime()) ? s : d.toLocaleString()
}

/**
 * Scoped API token manager: tokens let browser extensions and scripts reach only the routes their
 * scopes open. Scopes come from the modules that declare them.
 */
export function APITokensPane({ onNotify, confirm, scopeLabel }: APITokensPaneProps) {
  const [tokens, setTokens] = useState<APIToken[] | null>(null)
  const [scopes, setScopes] = useState<APITokenScope[]>([])
  const [name, setName] = useState('')
  const [picked, setPicked] = useState<string[]>([])
  const [busy, setBusy] = useState(false)
  const [secret, setSecret] = useState<{ name: string; value: string } | null>(null)
  const [copied, setCopied] = useState(false)

  const load = useCallback(() => {
    tokenApi.list().then(setTokens, (e) => onNotify('读取接入令牌失败：' + e.message, true))
  }, [onNotify])

  useEffect(() => {
    load()
    tokenApi.scopes().then(
      (r) => {
        setScopes(r.scopes || [])
        setPicked(r.extension_scopes || [])
      },
      () => setScopes([]),
    )
  }, [load])

  const label = (sc: string) => scopes.find((s) => s.id === sc)?.title || scopeLabel?.(sc) || sc

  const create = async () => {
    setBusy(true)
    try {
      const r = await tokenApi.create(name, picked)
      setSecret({ name: r.token.name, value: r.secret })
      setCopied(false)
      setName('')
      load()
    } catch (e: any) {
      onNotify(e.message, true)
    } finally {
      setBusy(false)
    }
  }

  const revoke = async (t: APIToken) => {
    const opts = { title: `撤销令牌「${t.name}」？`, description: '使用这个令牌的程序会立即失去访问权限。', confirmLabel: '撤销', danger: true }
    const ok = confirm ? await confirm(opts) : window.confirm(`${opts.title}\n\n${opts.description}`)
    if (!ok) return
    try {
      await tokenApi.revoke(t.id)
      onNotify('已撤销接入令牌')
      load()
    } catch (e: any) {
      onNotify(e.message, true)
    }
  }

  return (
    <div className="space-y-4">
      <Notice tone="info" icon={KeyRound}>
        浏览器扩展与脚本用令牌访问各模块声明的少数接口；令牌不能读取设置、管理令牌或执行本机命令。只保存哈希，明文仅在创建时显示一次。
      </Notice>

      {secret && (
        <div className="space-y-2 rounded-lg border border-hairline-soft bg-canvas p-3">
          <div className="text-[13px] font-medium text-ink">「{secret.name}」已创建：请立即复制，关闭后无法再次查看</div>
          <div className="flex gap-2">
            <input className="ui-input font-mono" readOnly value={secret.value} onFocus={(e) => e.currentTarget.select()} />
            <button
              type="button"
              className="ui-btn shrink-0"
              onClick={async () => {
                try {
                  await navigator.clipboard.writeText(secret.value)
                  setCopied(true)
                } catch {
                  onNotify('复制失败，请手动选择复制', true)
                }
              }}
            >
              {copied ? <Check className="h-3.5 w-3.5" /> : <Copy className="h-3.5 w-3.5" />}
              {copied ? '已复制' : '复制'}
            </button>
            <button type="button" className="ui-btn ui-btn-ghost shrink-0" onClick={() => setSecret(null)}>
              完成
            </button>
          </div>
        </div>
      )}

      <div className="space-y-3 rounded-lg border border-hairline-soft p-3">
        <Field label="名称">
          <input className="ui-input" value={name} onChange={(e) => setName(e.target.value)} placeholder="例如：Chrome 扩展" maxLength={80} />
        </Field>
        <div>
          <span className="ui-label">权限范围</span>
          {scopes.length === 0 ? (
            <div className="text-[12px] text-muted">当前没有模块声明可授予的权限范围。</div>
          ) : (
            <div className="grid gap-1.5 sm:grid-cols-2">
              {scopes.map((sc) => (
                <label key={sc.id} className="flex items-start gap-2 text-[13px]" title={sc.description}>
                  <input
                    type="checkbox"
                    className="mt-0.5"
                    checked={picked.includes(sc.id)}
                    onChange={(e) => setPicked(e.target.checked ? [...picked, sc.id] : picked.filter((x) => x !== sc.id))}
                  />
                  <span>
                    <span className="text-ink">{sc.title}</span>
                    <span className="ml-1.5 font-mono text-[11px] text-muted">{sc.id}</span>
                  </span>
                </label>
              ))}
            </div>
          )}
        </div>
        <button type="button" className="ui-btn ui-btn-primary" disabled={busy || picked.length === 0} onClick={create}>
          {busy ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <Plus className="h-3.5 w-3.5" />}
          创建令牌
        </button>
      </div>

      {tokens === null ? (
        <div className="ui-skeleton h-16 rounded-lg" />
      ) : tokens.length === 0 ? (
        <div className="text-[12px] text-muted">还没有接入令牌。</div>
      ) : (
        <ul className="divide-y divide-hairline-soft rounded-lg border border-hairline-soft">
          {tokens.map((t) => (
            <li key={t.id} className="flex items-center justify-between gap-3 px-3 py-2.5">
              <div className="min-w-0">
                <div className="flex items-center gap-2 text-[13px] font-medium text-ink">
                  <KeyRound className="h-3.5 w-3.5 text-muted" />
                  <span className="truncate">{t.name}</span>
                  <span className="font-mono text-[11px] text-muted">{t.hint}…</span>
                </div>
                <div className="mt-0.5 text-[12px] text-muted">
                  {t.scopes.map(label).join('、')} · 最近使用：{fmtTime(t.last_used_at)}
                </div>
              </div>
              <button type="button" className="ui-btn ui-btn-ghost shrink-0 text-tone-error" onClick={() => revoke(t)}>
                <Trash2 className="h-3.5 w-3.5" />
                撤销
              </button>
            </li>
          ))}
        </ul>
      )}
    </div>
  )
}
