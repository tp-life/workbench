import { useCallback, useEffect, useState, type ReactNode } from 'react'
import { Check, Copy, KeyRound, Loader2, Plus, Trash2 } from 'lucide-react'
import { Card, Field, formatTime, Notice } from '@workbench/ui'
import { emitSettingsChanged, useSettingsChanged } from './services/settingsBus'

export { tokenApi, type APIToken, type APITokenScope } from './services/apiTokens'
import { tokenApi, type APIToken, type APITokenScope } from './services/apiTokens'

export interface APITokensPaneProps {
  onNotify: (msg: string, isError?: boolean) => void
  /** Confirmation dialog for revoking; defaults to window.confirm. */
  confirm?: (opts: { title: string; description?: string; confirmLabel?: string; danger?: boolean }) => Promise<boolean>
  /** Labels scopes the registry does not describe (e.g. family members such as "inbound:<slug>"). */
  scopeLabel?: (scope: string) => string | undefined
  /** Replaces the opening notice (null hides it). */
  intro?: ReactNode
  /** Distribution cards between the creator and the token list (e.g. per-feature token creators). */
  sections?: ReactNode
  /** Shows the generic creator (name + scopes); default true. */
  showCreator?: boolean
  /** Heading and description of the token list card. */
  listTitle?: string
  listDescription?: ReactNode
}

/** Scopes that open a whole family (e.g. "inbound:*") are highlighted. */
const isBroadScope = (scope: string) => scope.endsWith(':*')

/**
 * Scoped API token manager: tokens let browser extensions and scripts reach only the routes their
 * scopes open. Scopes come from the modules that declare them.
 */
export function APITokensPane({
  onNotify,
  confirm,
  scopeLabel,
  intro,
  sections,
  showCreator = true,
  listTitle = '本机全部令牌',
  listDescription = '令牌只在签发它的设备上有效，不会同步；这里集中查看与撤销。',
}: APITokensPaneProps) {
  const [tokens, setTokens] = useState<APIToken[] | null>(null)
  const [scopes, setScopes] = useState<APITokenScope[]>([])
  const [name, setName] = useState('')
  const [picked, setPicked] = useState<string[]>([])
  const [busy, setBusy] = useState(false)
  const [secret, setSecret] = useState<{ name: string; value: string } | null>(null)
  const [copied, setCopied] = useState(false)

  const load = useCallback(() => {
    tokenApi.list().then(setTokens, (e) => {
      setTokens((prev) => prev ?? [])
      onNotify('读取令牌失败：' + e.message, true)
    })
  }, [onNotify])
  useSettingsChanged('tokens', load)

  useEffect(() => {
    load()
    if (!showCreator) return
    tokenApi.scopes().then(
      (r) => {
        setScopes(r.scopes || [])
        setPicked(r.extension_scopes || [])
      },
      () => setScopes([]),
    )
  }, [load, showCreator])

  const label = (sc: string) => scopes.find((s) => s.id === sc)?.title || scopeLabel?.(sc) || sc

  const create = async () => {
    setBusy(true)
    try {
      const r = await tokenApi.create(name, picked)
      setSecret({ name: r.token.name, value: r.secret })
      setCopied(false)
      setName('')
      emitSettingsChanged('tokens')
    } catch (e: any) {
      onNotify(e.message, true)
    } finally {
      setBusy(false)
    }
  }

  const revoke = async (t: APIToken) => {
    const opts = { title: `撤销令牌「${t.name}」？`, description: '使用这个令牌的程序或扩展会立即失效，需要换成新令牌。', confirmLabel: '撤销', danger: true }
    const ok = confirm ? await confirm(opts) : window.confirm(`${opts.title}\n\n${opts.description}`)
    if (!ok) return
    try {
      await tokenApi.revoke(t.id)
      onNotify('已撤销')
      emitSettingsChanged('tokens')
    } catch (e: any) {
      onNotify('撤销失败：' + e.message, true)
    }
  }

  return (
    <div className="space-y-4">
      {intro === undefined ? (
        <Notice tone="info" icon={KeyRound}>
          浏览器扩展与脚本用令牌访问各模块声明的少数接口；令牌不能读取设置、管理令牌或执行本机命令。只保存哈希，明文仅在创建时显示一次。
        </Notice>
      ) : (
        intro
      )}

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

      {showCreator && (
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
      )}

      {sections}

      <Card title={listTitle} description={listDescription}>
        {tokens === null ? (
          <div className="ui-skeleton h-12 rounded-lg" />
        ) : tokens.length === 0 ? (
          <div className="rounded-md bg-surface px-3 py-2 text-[12px] text-muted">本机还没有签发令牌。</div>
        ) : (
          <ul className="divide-y divide-hairline-soft rounded-lg border border-hairline text-[12px]">
            {tokens.map((t) => (
              <li key={t.id} className="flex items-center gap-2 px-3 py-2">
                <KeyRound className="h-3.5 w-3.5 shrink-0 text-muted" />
                <div className="min-w-0 flex-1">
                  <div className="flex flex-wrap items-center gap-1.5">
                    <span className="truncate text-[13px] text-body">{t.name}</span>
                    <span className="font-mono text-muted-soft">{t.hint}…</span>
                    {t.scopes.map((sc) => (
                      <span
                        key={sc}
                        className={`rounded-full px-2 py-px text-[11px] ${isBroadScope(sc) ? 'bg-tone-warn-soft text-tone-warn' : 'bg-surface-strong text-muted'}`}
                      >
                        {label(sc)}
                      </span>
                    ))}
                  </div>
                  <div className="text-muted-soft">
                    创建于 {formatTime(t.created_at)} · {t.last_used_at ? '最近使用 ' + formatTime(t.last_used_at) : '从未使用'}
                  </div>
                </div>
                <button type="button" className="ui-btn h-7 px-2 text-tone-error" title="撤销" aria-label={`撤销 ${t.name}`} onClick={() => void revoke(t)}>
                  <Trash2 className="h-3.5 w-3.5" />
                </button>
              </li>
            ))}
          </ul>
        )}
      </Card>
    </div>
  )
}
