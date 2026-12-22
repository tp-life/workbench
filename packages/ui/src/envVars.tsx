import { useState } from 'react'
import { Code2, Eye, EyeOff, Plus, Table2, Trash2 } from 'lucide-react'

/** One environment variable of a service or deployment. */
export interface EnvVar {
  key: string
  value: string
}

interface Props {
  title: string
  subtitle?: string
  value: EnvVar[]
  onChange: (next: EnvVar[]) => void
  inherited?: EnvVar[]
}

const SENSITIVE_RE = /(SECRET|TOKEN|PASSWORD|PASSWD|PWD|API_KEY|APIKEY|PRIVATE|DSN|AUTH)/i

export function parseEnvText(text: string): EnvVar[] {
  const out: EnvVar[] = []
  for (const rawLine of text.split('\n')) {
    const line = rawLine.trim()
    if (!line || line.startsWith('#')) continue
    const cleaned = line.startsWith('export ') ? line.slice(7).trim() : line
    const idx = cleaned.indexOf('=')
    if (idx <= 0) continue
    const key = cleaned.slice(0, idx).trim()
    let val = cleaned.slice(idx + 1).trim()
    if ((val.startsWith('"') && val.endsWith('"')) || (val.startsWith("'") && val.endsWith("'"))) {
      if (val.length >= 2) val = val.slice(1, -1)
    }
    if (key) out.push({ key, value: val })
  }
  return out
}

export function formatEnvText(list: EnvVar[]): string {
  return list
    .filter((kv) => kv.key.trim() !== '')
    .map((kv) => `${kv.key.trim()}=${kv.value}`)
    .join('\n')
}

export function EnvVarsEditor({ title, subtitle, value, onChange, inherited }: Props) {
  const [textMode, setTextMode] = useState(false)
  const [rawText, setRawText] = useState('')
  const [revealAll, setRevealAll] = useState(false)

  const list = value || []
  const overrideKeys = new Set(list.map((kv) => kv.key.trim()).filter(Boolean))

  const toggleMode = () => {
    if (!textMode) {
      setRawText(formatEnvText(list))
      setTextMode(true)
    } else {
      onChange(parseEnvText(rawText))
      setTextMode(false)
    }
  }

  const applyRawChange = (txt: string) => {
    setRawText(txt)
    onChange(parseEnvText(txt))
  }

  const overrideInherited = (kv: EnvVar) => {
    if (overrideKeys.has(kv.key)) return
    onChange([...list, { key: kv.key, value: kv.value }])
  }

  return (
    <div className="space-y-2.5 rounded-lg border border-hairline-soft bg-surface p-3.5">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="min-w-0">
          <div className="font-medium text-ink">{title}</div>
          {subtitle && <div className="mt-0.5 text-[12px] text-muted">{subtitle}</div>}
        </div>
        <div className="flex shrink-0 flex-wrap items-center gap-1.5">
          {!textMode && (
            <button
              type="button"
              onClick={() => setRevealAll((v) => !v)}
              className="ui-btn h-7 px-2.5 text-[12px] whitespace-nowrap"
              title="显示或隐藏敏感变量值"
            >
              {revealAll ? <EyeOff className="h-3 w-3" /> : <Eye className="h-3 w-3" />}
              {revealAll ? '隐藏敏感值' : '显示敏感值'}
            </button>
          )}
          <button
            type="button"
            onClick={toggleMode}
            className="ui-btn h-7 px-2.5 text-[12px] whitespace-nowrap"
          >
            {textMode ? <Table2 className="h-3 w-3 text-tone-info" /> : <Code2 className="h-3 w-3 text-tone-info" />}
            {textMode ? '表格编辑' : '粘贴 .env 文本'}
          </button>
          {!textMode && (
            <button
              type="button"
              onClick={() => onChange([...list, { key: '', value: '' }])}
              className="ui-btn h-7 px-2.5 text-[12px] whitespace-nowrap"
            >
              <Plus className="h-3 w-3" /> 添加变量
            </button>
          )}
        </div>
      </div>

      {/* Show inherited service-level defaults when editing a specific instance */}
      {inherited && inherited.length > 0 && (
        <div className="rounded-lg border border-hairline bg-tone-info-soft px-3 py-2">
          <div className="mb-1.5 text-[12px] font-medium text-tone-info">
            继承自服务模板的默认变量（{inherited.length} 项，本实例未覆盖时自动生效）
          </div>
          <div className="flex flex-wrap gap-1.5">
            {inherited.map((kv, idx) => {
              const overridden = overrideKeys.has(kv.key.trim())
              const masked = !revealAll && SENSITIVE_RE.test(kv.key) ? '••••••' : kv.value
              return (
                <div
                  key={`${kv.key}-${idx}`}
                  className={`inline-flex items-center gap-1.5 rounded-md border px-2 py-1 font-mono text-[11px] ${
                    overridden
                      ? 'border-hairline bg-canvas text-muted line-through'
                      : 'border-hairline bg-canvas text-body'
                  }`}
                >
                  <span className="text-tone-info">{kv.key}</span>
                  <span>=</span>
                  <span className="max-w-[140px] truncate">{masked}</span>
                  {!overridden && !textMode && (
                    <button
                      type="button"
                      onClick={() => overrideInherited(kv)}
                      className="ml-0.5 rounded bg-surface-strong px-1 py-0.5 font-sans text-[11px] text-tone-warn hover:bg-surface-strong"
                    >
                      覆盖
                    </button>
                  )}
                </div>
              )
            })}
          </div>
        </div>
      )}

      {textMode ? (
        <div className="space-y-1">
          <textarea
            rows={5}
            value={rawText}
            onChange={(e) => applyRawChange(e.target.value)}
            placeholder={'PORT=8080\nAPP_ENV=production\nDATABASE_URL=postgres://user:pass@127.0.0.1:5432/db'}
            className="ui-textarea font-mono text-[12px]"
          />
          <div className="text-[11px] text-muted">支持直接粘贴 .env 内容，自动忽略 # 注释行与 export 前缀</div>
        </div>
      ) : list.length === 0 ? (
        <div className="rounded-lg border border-dashed border-hairline-soft py-3 text-center text-[12px] text-muted">
          暂无自定义变量，点击右上角「添加变量」或「粘贴 .env 文本」快速录入
        </div>
      ) : (
        <div className="space-y-1.5">
          {list.map((kv, i) => {
            const isSecret = !revealAll && SENSITIVE_RE.test(kv.key)
            return (
              <div key={i} className="flex flex-wrap items-center gap-2 sm:flex-nowrap">
                <input
                  value={kv.key}
                  onChange={(e) => {
                    const next = [...list]
                    next[i] = { ...kv, key: e.target.value }
                    onChange(next)
                  }}
                  placeholder="KEY (如 PORT / REDIS_URL)"
                  className="ui-input min-w-[120px] flex-1 font-mono sm:w-1/3 sm:flex-none"
                />
                <span className="hidden text-muted sm:inline">=</span>
                <input
                  type={isSecret ? 'password' : 'text'}
                  value={kv.value}
                  onChange={(e) => {
                    const next = [...list]
                    next[i] = { ...kv, value: e.target.value }
                    onChange(next)
                  }}
                  placeholder="VALUE"
                  className="ui-input flex-1 font-mono"
                />
                <button
                  type="button"
                  onClick={() => onChange(list.filter((_, idx) => idx !== i))}
                  className="inline-flex h-9 w-8 shrink-0 items-center justify-center rounded-lg text-muted hover:bg-tone-error-soft hover:text-tone-error"
                >
                  <Trash2 className="h-3.5 w-3.5" />
                </button>
              </div>
            )
          })}
        </div>
      )}
    </div>
  )
}
