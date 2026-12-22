import { useCallback, useEffect, useState } from 'react'
import { ArrowUpRight, Sparkles } from 'lucide-react'
import { Pill } from '@workbench/ui'
import { aiApi, type AISettings } from './AISettingsPane'
import { useShellChrome } from './services/chrome'
import { useLiveEvent } from './services/live'
import { useSettingsChanged } from './services/settingsBus'

/** Read-only global AI status summary card with deep-link to Panel Settings -> AI. */
export function AIStatusCard({ onBeforeOpen }: { onBeforeOpen?: () => void }) {
  const { openPanelSettings } = useShellChrome()
  const [cfg, setCfg] = useState<AISettings | null>(null)

  const load = useCallback(() => {
    aiApi.settings().then(setCfg, () => {})
  }, [])

  useEffect(() => {
    load()
  }, [load])

  useSettingsChanged('ai', load)
  useLiveEvent((ev) => {
    if (ev.type === 'preferences.changed') load()
  })

  return (
    <div className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-hairline-soft bg-surface px-4 py-3">
      <div className="min-w-0">
        <div className="flex flex-wrap items-center gap-2 text-[13px] font-medium text-ink">
          <Sparkles className="h-4 w-4 text-primary" />
          <span>AI 模型（全局共享）</span>
          {cfg && (
            <Pill tone={cfg.has_key ? 'ok' : 'warn'} dot>
              {cfg.has_key ? `${cfg.model}${cfg.via_proxy ? ' · 经代理' : ''}` : '未配置'}
            </Pill>
          )}
        </div>
        <div className="mt-0.5 text-[12px] text-muted">
          所有模块的 AI 能力共用同一套模型配置，请在全局「面板设置 → AI 模型」统一管理。
        </div>
      </div>
      <button
        type="button"
        className="ui-btn shrink-0"
        onClick={() => {
          onBeforeOpen?.()
          openPanelSettings('ai')
        }}
      >
        前往面板设置
        <ArrowUpRight className="h-3.5 w-3.5" />
      </button>
    </div>
  )
}
