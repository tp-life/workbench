import React, { useCallback, useEffect, useState } from 'react'
import {
  Bookmark,
  CheckCircle2,
  ExternalLink,
  Eye,
  Headphones,
  Play,
  Plus,
  Sparkles,
  Star,
  Timer,
  Trash2,
  Waves,
} from 'lucide-react'
import { createWorkbenchApp } from '@workbench/shell'
import { Card, EmptyState, Pill } from '@workbench/ui'
import type { WorkbenchModuleContext, WorkbenchModuleUI } from '@workbench/sdk'

interface BookmarkItem {
  id: number
  title: string
  url: string
  note: string
  tag: string
  source: string
  starred: boolean
  created_at: string
}

// Shared reactive state only within the Pomodoro module itself (zero imports into Bookmarks!)
let activeFocusTopic = '深度架构设计与代码重构'
const topicListeners = new Set<(topic: string) => void>()
function setFocusTopic(next: string) {
  activeFocusTopic = next
  topicListeners.forEach((fn) => fn(next))
}

// ============================================================================
// Module 1: Bookmarks (Exposes `bookmarks.item.actions` typed extension slot)
// ============================================================================

function BookmarksPage({ ctx, activeTab }: { ctx: WorkbenchModuleContext; activeTab: string }) {
  const [items, setItems] = useState<BookmarkItem[]>([])
  const [title, setTitle] = useState('')
  const [url, setUrl] = useState('')
  const [note, setNote] = useState('')
  const [tag, setTag] = useState('architecture')
  const [, setSlotVersion] = useState(0)

  const load = useCallback(async () => {
    const qs = activeTab === 'starred' ? '?starred=1' : ''
    const res = await ctx.apiFetch<{ items: BookmarkItem[] }>(`/api/bookmarks/${qs}`)
    setItems(res.items || [])
  }, [activeTab, ctx])

  useEffect(() => {
    void load()
  }, [load])

  useEffect(() => {
    return ctx.slots.subscribe(() => setSlotVersion((v) => v + 1))
  }, [ctx.slots])

  const handleAdd = async (e: React.FormEvent) => {
    e.preventDefault()
    if (!title.trim()) return
    try {
      await ctx.apiFetch('/api/bookmarks/', {
        method: 'POST',
        body: JSON.stringify({ title, url, note, tag }),
      })
      setTitle('')
      setUrl('')
      setNote('')
      ctx.ui.toast({ tone: 'ok', message: '已收录至灵感书签库' })
      await load()
    } catch (err: any) {
      ctx.ui.toast({ tone: 'error', message: err.message })
    }
  }

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 20 }}>
      <Card
        title="新增灵感或技术书签"
        subtitle="数据存储于模块独立迁移表 bookmarks_items（_module_schema_versions 独立追踪版本）"
      >
        <form onSubmit={handleAdd} style={{ display: 'grid', gridTemplateColumns: '2fr 2fr 1fr auto', gap: 10 }}>
          <input
            className="ui-input"
            placeholder="标题（例如：Backstage Frontend System 架构笔记）"
            value={title}
            onChange={(e) => setTitle(e.target.value)}
          />
          <input
            className="ui-input"
            placeholder="链接 URL（可选）"
            value={url}
            onChange={(e) => setUrl(e.target.value)}
          />
          <input
            className="ui-input"
            placeholder="分类标签"
            value={tag}
            onChange={(e) => setTag(e.target.value)}
          />
          <button type="submit" className="ui-btn ui-btn-primary">
            <Plus size={15} />
            <span>收录</span>
          </button>
          <input
            className="ui-input"
            style={{ gridColumn: 'span 4' }}
            placeholder="补充摘要或思考笔记（可选）"
            value={note}
            onChange={(e) => setNote(e.target.value)}
          />
        </form>
      </Card>

      {items.length === 0 ? (
        <EmptyState
          title={activeTab === 'starred' ? '暂无星标书签' : '书签库还是空的'}
          hint="在上方添加一条书签，或前往「专注电台」完成一次复盘并跨模块一键沉淀到这里。"
        />
      ) : (
        <div style={{ display: 'flex', flexDirection: 'column', gap: 12 }}>
          {items.map((item) => {
            // Query actions dynamically injected by OTHER enabled modules into `bookmarks.item.actions`
            const injectedActions = ctx.slots.getActions<BookmarkItem>('bookmarks.item.actions', item)

            return (
              <div key={item.id} className="ui-card" style={{ padding: '14px 18px' }}>
                <div style={{ display: 'flex', alignItems: 'flex-start', justifyContent: 'space-between', gap: 12 }}>
                  <div>
                    <div style={{ display: 'flex', alignItems: 'center', gap: 8, flexWrap: 'wrap' }}>
                      <span style={{ fontSize: 15, fontWeight: 600 }}>{item.title}</span>
                      <Pill tone="muted" label={`#${item.tag}`} />
                      {item.source !== 'manual' && <Pill tone="info" label={`来自 ${item.source}`} />}
                    </div>
                    {item.url && (
                      <a
                        href={item.url}
                        target="_blank"
                        rel="noreferrer"
                        style={{
                          display: 'inline-flex',
                          alignItems: 'center',
                          gap: 4,
                          fontSize: 12.5,
                          color: 'var(--color-primary)',
                          marginTop: 4,
                          textDecoration: 'none',
                        }}
                      >
                        <span>{item.url}</span>
                        <ExternalLink size={12} />
                      </a>
                    )}
                    {item.note && (
                      <div style={{ fontSize: 13, color: 'var(--color-muted)', marginTop: 6 }}>{item.note}</div>
                    )}
                  </div>

                  <div style={{ display: 'flex', alignItems: 'center', gap: 6, flexShrink: 0, flexWrap: 'wrap' }}>
                    {/* Render cross-module slot actions (automatically disappears if Pomodoro module is disabled!) */}
                    {injectedActions.map((act) => (
                      <button
                        key={act.id}
                        type="button"
                        className="ui-btn"
                        style={{ height: 30, fontSize: 12 }}
                        onClick={() => void act.run(item, ctx)}
                      >
                        <Timer size={13} />
                        <span>{act.label}</span>
                      </button>
                    ))}

                    <button
                      type="button"
                      className="ui-btn ui-btn-ghost"
                      style={{ height: 30, padding: '0 8px' }}
                      title="在宿主顶层抽屉预览详情"
                      onClick={() =>
                        ctx.ui.openDrawer({
                          title: item.title,
                          subtitle: `收录时间：${new Date(item.created_at).toLocaleString()} · 来源：${item.source}`,
                          render: ({ close }) => (
                            <div style={{ display: 'flex', flexDirection: 'column', gap: 12 }}>
                              <div>
                                <Pill tone="info" label={`标签：${item.tag}`} />
                              </div>
                              {item.url && (
                                <div className="font-mono" style={{ fontSize: 12.5, wordBreak: 'break-all' }}>
                                  {item.url}
                                </div>
                              )}
                              <p style={{ fontSize: 13.5, lineHeight: 1.65, margin: 0 }}>
                                {item.note || '暂无补充笔记。'}
                              </p>
                              <div style={{ marginTop: 12 }}>
                                <button type="button" className="ui-btn" onClick={close}>
                                  关闭抽屉
                                </button>
                              </div>
                            </div>
                          ),
                        })
                      }
                    >
                      <Eye size={14} />
                    </button>

                    <button
                      type="button"
                      className="ui-btn ui-btn-ghost"
                      style={{
                        height: 30,
                        padding: '0 8px',
                        color: item.starred ? 'var(--color-tone-warn)' : 'var(--color-muted)',
                      }}
                      onClick={async () => {
                        await ctx.apiFetch(`/api/bookmarks/${item.id}/star`, { method: 'PATCH' })
                        await load()
                      }}
                      title="切换星标"
                    >
                      <Star size={14} fill={item.starred ? 'currentColor' : 'none'} />
                    </button>

                    <button
                      type="button"
                      className="ui-btn ui-btn-ghost"
                      style={{ height: 30, padding: '0 8px', color: 'var(--color-tone-error)' }}
                      onClick={async () => {
                        const res = await ctx.ui.confirm({
                          title: '确认删除这条灵感书签？',
                          description: `删除「${item.title}」后无法撤销。此弹窗由宿主 ctx.ui.confirm 统一托管渲染。`,
                          confirmLabel: '确认删除',
                          tone: 'danger',
                        })
                        if (!res.confirmed) return
                        await ctx.apiFetch(`/api/bookmarks/${item.id}`, { method: 'DELETE' })
                        ctx.ui.toast({ tone: 'info', message: '书签已移除' })
                        await load()
                      }}
                      title="删除"
                    >
                      <Trash2 size={14} />
                    </button>
                  </div>
                </div>
              </div>
            )
          })}
        </div>
      )}
    </div>
  )
}

const bookmarksModule: WorkbenchModuleUI = {
  id: 'bookmarks',
  title: '灵感书签',
  subtitle: '独立表迁移与开放能力提供方',
  icon: 'bookmark',
  navItems: [
    { id: 'all', label: '全部收录' },
    { id: 'starred', label: '星标精选' },
  ],
  commands: [
    {
      id: 'new-bookmark',
      title: '灵感书签：前往快速收录',
      run: (ctx) => ctx.navigate({ module: 'bookmarks', tab: 'all' }),
    },
  ],
  Page: BookmarksPage,
}

// ============================================================================
// Module 2: Pomodoro Focus Radio (Drives 3-track MediaService + Calls Broker)
// ============================================================================

interface FocusSessionBody {
  topic: string
  minutes: number
  note: string
}

function PomodoroPage({ ctx }: { ctx: WorkbenchModuleContext }) {
  const [topic, setTopic] = useState(activeFocusTopic)
  const [note, setNote] = useState('')
  const [minutes, setMinutes] = useState(25)
  const [secondsLeft, setSecondsLeft] = useState(25 * 60)
  const [running, setRunning] = useState(false)
  const [sessions, setSessions] = useState<{ record_id: string; body: FocusSessionBody; updated_at: string }[]>([])

  useEffect(() => {
    const fn = (next: string) => setTopic(next)
    topicListeners.add(fn)
    return () => {
      topicListeners.delete(fn)
    }
  }, [])

  const loadSessions = useCallback(async () => {
    const list = await ctx.collection<FocusSessionBody>('sessions').list()
    setSessions(list)
  }, [ctx])

  useEffect(() => {
    void loadSessions()
  }, [loadSessions])

  useEffect(() => {
    if (!running) return
    const timer = window.setInterval(() => {
      setSecondsLeft((prev) => {
        if (prev <= 1) {
          setRunning(false)
          ctx.media.playSfx('done')
          ctx.ui.toast({ tone: 'ok', message: `专注完成：${topic}` })
          return 0
        }
        return prev - 1
      })
    }, 1000)
    return () => window.clearInterval(timer)
  }, [ctx.media, ctx.ui, running, topic])

  const mm = String(Math.floor(secondsLeft / 60)).padStart(2, '0')
  const ss = String(secondsLeft % 60).padStart(2, '0')
  const canSaveToBookmarks = ctx.capabilities.isAvailable('bookmarks.quick_save.v1')

  const completeAndLog = async (alsoBookmark: boolean) => {
    const recId = `sess-${Date.now()}`
    await ctx.collection<FocusSessionBody>('sessions').put(
      recId,
      { topic, minutes, note },
      { idxStr1: 'completed', idxNum1: minutes },
    )
    ctx.media.playSfx('done')

    if (alsoBookmark && canSaveToBookmarks) {
      await ctx.capabilities.call('bookmarks.quick_save.v1', {
        title: `[专注复盘] ${topic}`,
        note: note || `完成 ${minutes} 分钟深度专注`,
        tag: 'focus-log',
        starred: true,
      })
      ctx.ui.toast({ tone: 'ok', message: '已记录专注流水并通过 Broker 沉淀至灵感书签！' })
    } else {
      ctx.ui.toast({ tone: 'ok', message: '已保存至 Tier 2 HLC 同步集合 (module_records)' })
    }
    setNote('')
    await loadSessions()
  }

  return (
    <div style={{ display: 'grid', gridTemplateColumns: 'repeat(12, minmax(0, 1fr))', gap: 18 }}>
      <div style={{ gridColumn: 'span 7', display: 'flex', flexDirection: 'column', gap: 16 }}>
        <Card
          title="专注番茄钟与多轨声景控制台"
          subtitle="演示主音轨（专注双耳节拍）+ 环境白噪音轨（自动闪避 Auto-Ducking 28%）+ 提示音效轨同时工作"
          action={<Pill tone={running ? 'ok' : 'muted'} label={running ? '专注计时中' : '待机'} />}
        >
          <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', margin: '10px 0 18px' }}>
            <div>
              <div style={{ fontSize: 12.5, color: 'var(--color-muted)' }}>当前研读/专注主题</div>
              <input
                className="ui-input"
                style={{ marginTop: 6, width: 320, fontWeight: 600 }}
                value={topic}
                onChange={(e) => {
                  setTopic(e.target.value)
                  setFocusTopic(e.target.value)
                }}
              />
            </div>
            <div className="font-mono" style={{ fontSize: 42, fontWeight: 700, letterSpacing: '-0.03em' }}>
              {mm}:{ss}
            </div>
          </div>

          <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap', marginBottom: 16 }}>
            <button
              type="button"
              className="ui-btn ui-btn-primary"
              onClick={() => {
                if (!running && secondsLeft === 0) setSecondsLeft(minutes * 60)
                setRunning((v) => !v)
                ctx.media.playSfx('chime')
              }}
            >
              <Timer size={15} />
              <span>{running ? '暂停计时' : '开始专注计时'}</span>
            </button>

            <button
              type="button"
              className="ui-btn"
              onClick={() => {
                setRunning(false)
                setSecondsLeft(minutes * 60)
              }}
            >
              重置 ({minutes}m)
            </button>

            {[15, 25, 45].map((m) => (
              <button
                key={m}
                type="button"
                className="ui-btn ui-btn-ghost"
                onClick={() => {
                  setMinutes(m)
                  setRunning(false)
                  setSecondsLeft(m * 60)
                }}
              >
                {m} 分钟
              </button>
            ))}
          </div>

          {/* 3-Track Audio Mixer Triggers */}
          <div
            style={{
              padding: 14,
              borderRadius: 'var(--radius-lg)',
              background: 'var(--color-surface)',
              border: '1px solid var(--color-hairline)',
              display: 'flex',
              flexDirection: 'column',
              gap: 10,
            }}
          >
            <div style={{ fontSize: 13, fontWeight: 600 }}>宿主三轨播放器联动测试（点击后观察右下角全局悬浮控制栏）</div>
            <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap' }}>
              <button
                type="button"
                className="ui-btn"
                onClick={() =>
                  ctx.media.playAmbient({
                    id: 'ambient-rain',
                    title: '深夜细雨白噪音',
                    synthPreset: 'rain',
                  })
                }
              >
                <Headphones size={14} />
                <span>环境轨：细雨声</span>
              </button>

              <button
                type="button"
                className="ui-btn"
                onClick={() =>
                  ctx.media.playAmbient({
                    id: 'ambient-waves',
                    title: '海岸潮汐白噪音',
                    synthPreset: 'waves',
                  })
                }
              >
                <Waves size={14} />
                <span>环境轨：海浪声</span>
              </button>

              <button
                type="button"
                className="ui-btn"
                onClick={() =>
                  ctx.media.playMain({
                    id: 'main-binaural',
                    title: `专注引导声 · ${topic.slice(0, 14)}`,
                    subtitle: '4Hz Alpha 双耳节拍',
                    synthPreset: 'focus-tone',
                    sourceRoute: { module: 'pomodoro' },
                  })
                }
              >
                <Play size={14} />
                <span>主音轨：播放专注引导音（触发环境音自动闪避）</span>
              </button>

              <button type="button" className="ui-btn ui-btn-ghost" onClick={() => ctx.media.playSfx('done')}>
                <Sparkles size={14} />
                <span>音效轨：清脆钟声</span>
              </button>
            </div>
          </div>
        </Card>

        <Card
          title="专注复盘与跨模块能力输出"
          subtitle={
            canSaveToBookmarks
              ? '检测到 bookmarks.quick_save.v1 已就绪：可不经直接耦合一键写入灵感书签模块'
              : '灵感书签模块当前已停用，仅写入本模块 Tier 2 同步集合（优雅降级）'
          }
        >
          <textarea
            className="ui-input"
            style={{ height: 76, padding: 10, resize: 'vertical' }}
            placeholder="记录本次专注的核心结论、待办或代码思路…"
            value={note}
            onChange={(e) => setNote(e.target.value)}
          />
          <div style={{ display: 'flex', gap: 10, marginTop: 12, flexWrap: 'wrap' }}>
            <button type="button" className="ui-btn" onClick={() => void completeAndLog(false)}>
              <CheckCircle2 size={15} />
              <span>仅归档专注记录</span>
            </button>

            {canSaveToBookmarks && (
              <button type="button" className="ui-btn ui-btn-primary" onClick={() => void completeAndLog(true)}>
                <Bookmark size={15} />
                <span>归档并通过 Broker 沉淀为星标书签</span>
              </button>
            )}
          </div>
        </Card>
      </div>

      <div style={{ gridColumn: 'span 5' }}>
        <Card
          title="近期专注流水 (Tier 2 HLC 集合)"
          subtitle="无需编写 SQL 建表，自动存储在宿主 module_records 并具备字段级 HLC 同步能力"
        >
          {sessions.length === 0 ? (
            <div style={{ fontSize: 13, color: 'var(--color-muted)' }}>暂无专注归档记录。</div>
          ) : (
            <div style={{ display: 'flex', flexDirection: 'column', gap: 10 }}>
              {sessions.map((s) => (
                <div
                  key={s.record_id}
                  style={{
                    padding: '10px 12px',
                    borderRadius: 'var(--radius-md)',
                    background: 'var(--color-surface)',
                    border: '1px solid var(--color-hairline)',
                  }}
                >
                  <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center' }}>
                    <span style={{ fontWeight: 600, fontSize: 13.5 }}>{s.body?.topic}</span>
                    <Pill tone="ok" label={`${s.body?.minutes || 25} 分钟`} />
                  </div>
                  {s.body?.note && (
                    <div style={{ fontSize: 12.5, color: 'var(--color-muted)', marginTop: 4 }}>{s.body.note}</div>
                  )}
                </div>
              ))}
            </div>
          )}
        </Card>
      </div>
    </div>
  )
}

const pomodoroModule: WorkbenchModuleUI = {
  id: 'pomodoro',
  title: '专注电台',
  subtitle: '三轨混音与跨模块能力消费方',
  icon: 'timer',
  activationEvents: ['onStartup'],
  setup(ctx) {
    // Inject a typed action button into Bookmarks' `bookmarks.item.actions` slot!
    return ctx.slots.contributeAction<{ title: string; url?: string }>({
      id: 'pomodoro.focus_on_bookmark',
      contributorId: 'pomodoro',
      target: 'bookmarks.item.actions',
      label: '送入专注电台',
      run: (bookmarkItem, callerCtx) => {
        setFocusTopic(bookmarkItem.title)
        callerCtx.media.playAmbient({
          id: 'ambient-rain',
          title: '深夜细雨白噪音',
          synthPreset: 'rain',
        })
        callerCtx.ui.toast({ tone: 'ok', message: `已切换专注主题：${bookmarkItem.title}` })
        callerCtx.navigate({ module: 'pomodoro' })
      },
    })
  },
  commands: [
    {
      id: 'start-rain',
      title: '专注电台：播放细雨白噪音环境轨',
      run: (ctx) => ctx.media.playAmbient({ id: 'ambient-rain', title: '深夜细雨白噪音', synthPreset: 'rain' }),
    },
  ],
  Page: PomodoroPage,
}

// Mount StarterHub standalone Workbench distribution
createWorkbenchApp({
  modules: [bookmarksModule, pomodoroModule],
}).mount('#root')
