import { type ComponentType, type ReactNode } from 'react'
import { ModuleSidebarLayout, SidebarNav, type SidebarNavItem } from '../ModuleSidebarLayout'
import { FrameFooterSettings, FrameLayout, FrameSidebarNav, useInShellFrame } from '../layout/AppShell'
import { useShellModuleLabel } from '../layout/shared'
import { AlertsBar as HomeAlertsBar } from '../home/HomeModule'
import { SlotActionBar, SlotCardHost, type SlotActionBarProps, type SlotCardHostProps } from '../SlotHost'

/*
 * Shell components a module page renders into (contract v2): the page layout (module nav, footer,
 * actions, topbar extra), the module nav, the sidebar-footer settings popover and the slot hosts.
 * The shell supplies its own (configureShellComponents: the flagship portals them into its chrome);
 * the defaults are the kernel's own: inside <AppShell> the layout portals into its slots, elsewhere it
 * falls back to a self-contained sidebar layout.
 */

export interface ShellLayoutProps {
  actions?: ReactNode
  nav?: ReactNode
  footer?: ReactNode
  topbarExtra?: ReactNode
  /** Full-bleed content (no padding). */
  bleed?: boolean
  hideSidebar?: boolean
  children?: ReactNode
}

export interface ModuleFooterSettingsProps {
  label: ReactNode
  extra?: ReactNode
  title: string
  children: (close: () => void) => ReactNode
}

export interface ShellComponents {
  // Loosely typed: a host's components may take a superset of the props (e.g. a required icon).
  ShellLayout?: ComponentType<any>
  SidebarNav?: ComponentType<any>
  ModuleFooterSettings?: ComponentType<any>
  SlotActionBar?: ComponentType<any>
  SlotCardHost?: ComponentType<any>
  /** Native file / folder picker next to a path input (desktop hosts only). */
  PathPickButton?: ComponentType<any>
  /** Opens a directory chooser: the desktop's native dialog, else `fallback` (the page's own browser). */
  chooseDirectory?: (opts: ChooseDirectoryOptions) => void
  /** Page of a module whose feature is turned off (offers to turn it on). */
  ModuleDisabled?: ComponentType<any>
  /** Read-only Markdown (AI answers, cards, READMEs). */
  Markdown?: ComponentType<any>
  /** Code editor with highlighting, line marks and selections. */
  CodeEditor?: ComponentType<any>
  /** The alerts strip of the modules' summaries (home and 部署 · 概览). */
  AlertsBar?: ComponentType<any>
  /** Hook: the label of a module ID as the shell shows it (switcher, plugins, merged modules). */
  useModuleLabel?: () => (id: string) => string
}

let comps: ShellComponents = {}

export function configureShellComponents(c: ShellComponents) {
  comps = { ...comps, ...c }
}

export function ShellLayout(props: ShellLayoutProps) {
  const C = comps.ShellLayout
  const inFrame = useInShellFrame()
  if (C) return <C {...props} />
  if (inFrame) return <FrameLayout {...props} children={props.children} />
  return (
    <ModuleSidebarLayout actions={props.actions} nav={props.nav} footer={props.footer}>
      {props.children}
    </ModuleSidebarLayout>
  )
}

export function ShellSidebarNav<T extends string = string>(props: { items: SidebarNavItem<T>[]; active: T; onSelect: (id: T) => void }) {
  const C = comps.SidebarNav
  const inFrame = useInShellFrame()
  if (C) return <C {...props} />
  if (inFrame) return <FrameSidebarNav {...(props as any)} />
  return <SidebarNav {...props} />
}

export function ModuleFooterSettings(props: ModuleFooterSettingsProps) {
  const C = comps.ModuleFooterSettings
  if (C) return <C {...props} />
  return <FrameFooterSettings {...props} />
}

/** Typed cross-module / plugin actions of a slot (the kernel SlotActionBar unless the host replaces it). */
export function ShellSlotActionBar(props: SlotActionBarProps<any>) {
  const C = comps.SlotActionBar || SlotActionBar
  return <C {...props} />
}

/** Cards of a slot (the kernel SlotCardHost unless the host replaces it). */
export function ShellSlotCardHost(props: SlotCardHostProps<any>) {
  const C = comps.SlotCardHost || SlotCardHost
  return <C {...props} />
}

export interface PathPickButtonProps {
  directory?: boolean
  current?: string
  title?: string
  onPick: (path: string) => void
  className?: string
}

export interface ChooseDirectoryOptions {
  current?: string
  title?: string
  onPick: (path: string) => void
  fallback: () => void
}

/** Opens a local directory chooser: the host's native dialog when it has one, otherwise `fallback`. */
export function chooseDirectory(opts: ChooseDirectoryOptions) {
  if (comps.chooseDirectory) comps.chooseDirectory(opts)
  else opts.fallback()
}

/** A native file / folder picker button; renders nothing unless the host provides one (desktop). */
export function PathPickButton(props: PathPickButtonProps) {
  const C = comps.PathPickButton
  return C ? <C {...props} /> : null
}

export interface ModuleDisabledProps {
  moduleId: string
  /** Keeps the sidebar of a module whose other pages still work (merged modules). */
  nav?: ReactNode
}

/** Shown instead of a page whose feature is off (the host's page offers to turn it back on). */
export function ModuleDisabled(props: ModuleDisabledProps) {
  const C = comps.ModuleDisabled
  if (C) return <C {...props} />
  return (
    <ShellLayout nav={props.nav}>
      <div className="flex h-full items-center justify-center p-8 text-[13px] text-muted">该功能已停用，可在设置中心的「功能模块」里重新启用。</div>
    </ShellLayout>
  )
}

export interface MarkdownProps {
  text: string
  /** Panel and card size instead of the note size. */
  compact?: boolean
  className?: string
  onRelativeLink?: (href: string) => void
}

/** Read-only Markdown; without a host renderer the text shows as it is. */
export function Markdown(props: MarkdownProps) {
  const C = comps.Markdown
  if (C) return <C {...props} />
  const { text, compact = true, className = '' } = props
  return <div className={`note-prose min-w-0 whitespace-pre-wrap ${compact ? 'is-compact' : ''} ${className}`}>{text}</div>
}

export interface CodeLineMark {
  line: number
  kind?: string
  note?: string
}

export interface CodeEditorProps {
  value: string
  onChange?: (val: string) => void
  readOnly?: boolean
  /** highlight.js language; '' is plain text. */
  language?: string
  /** Identifier kinds from the code analysis, for exact colours. */
  tokenKinds?: Record<string, any> | null
  errorLines?: number[]
  activeLine?: number | null
  /** Highlighted line range (read-only view). */
  activeRange?: { from: number; to: number } | null
  /** Read-only view: the user selected text spanning these lines. */
  onSelectLines?: (from: number, to: number) => void
  lineMarks?: CodeLineMark[]
  onLineClick?: (line: number, lineText: string) => void
  onSymbolClick?: (symbol: string, line: number) => void
  onRunShortcut?: () => void
  minHeight?: number
  className?: string
}

/** Code editor (the host's: highlighting, marks, symbol clicks); a plain textarea by default. */
export function CodeEditor(props: CodeEditorProps) {
  const C = comps.CodeEditor
  if (C) return <C {...props} />
  return (
    <textarea
      value={props.value ?? ''}
      onChange={(e) => props.onChange?.(e.target.value)}
      readOnly={props.readOnly}
      spellCheck={false}
      className={`w-full rounded-md border border-hairline bg-surface p-3 font-mono text-[12.5px] ${props.className || ''}`}
      style={{ minHeight: props.minHeight ?? 320 }}
    />
  )
}

/** The alerts strip of module summaries; renders nothing without the host's. */
export function AlertsBar(props: { summaries: any[]; label: (id: string) => string }) {
  const C = comps.AlertsBar || HomeAlertsBar
  return <C {...props} />
}

/** The label of a module ID as the shell shows it (module table, switcher, merged modules; else the ID). */
export function useModuleLabel(): (id: string) => string {
  return (comps.useModuleLabel || useShellModuleLabel)()
}
