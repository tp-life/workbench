import type { ComponentType } from 'react'

/*
 * The shell's module table: what the rail, the ⌘K palette, the "更多" popover and the home page show
 * for each module. A distribution describes its modules once (createWorkbenchApp derives it from the
 * modules' declarations; a hand-assembled shell calls configureShellModules).
 */

export interface ShellModuleMeta {
  id: string
  label: string
  sub: string
  icon: ComponentType<any>
  /** Sidebar group; modules outside `groups` follow the listed groups. */
  group?: string
  /** Has its own switch, settings and home blocks, but its pages live inside this module (no rail entry). */
  mergedInto?: string
  isNew?: boolean
  /** Always on (no feature switch). */
  locked?: boolean
  /** Extra ⌘K / "更多" search keywords (aliases, English IDs, pinyin). */
  keywords?: string[]
  /** Short tag the ⌘K palette shows on this module's commands (default: label). */
  tag?: string
}

/** How a connector module from the backend manifest looks in the rail. */
export interface ShellConnectorMeta {
  icon: ComponentType<any>
  /** Tile color classes. */
  color: string
  sub: string
  /** Sidebar label overriding the connector title. */
  label?: string
}

export interface ShellModulesConfig {
  /** The always-present first entry (the workbench home). */
  home: ShellModuleMeta
  /** Builtin modules in default order, merged ones included. */
  modules: ShellModuleMeta[]
  /** Sidebar group order. */
  groups?: string[]
  /**
   * IDs without a rail entry that still report summaries, alerts and activity under their own id
   * (e.g. a module whose pages moved into another one).
   */
  summaryOnly?: Record<string, ShellModuleMeta>
  /** Connector modules the shell knows by ID. */
  connectors?: Record<string, ShellConnectorMeta>
  fallbackConnector?: ShellConnectorMeta
  /** Connector IDs never listed as their own rail entry (a builtin module shows them). */
  hiddenConnectors?: string[]
  /** Group of connector modules (default: the first group). */
  connectorGroup?: string
  /** Group of plugin pages and dynamic connectors (default: the last group). */
  extensionGroup?: string
  /** Search keywords of IDs that are not modules in this table (connectors, aliases). */
  keywords?: Record<string, string[]>
  /** ⌘K tags of IDs that are not modules in this table (aliases, connectors). */
  tags?: Record<string, string>
}

const DefaultIcon: ComponentType<any> = () => null

let config: ShellModulesConfig = {
  home: { id: 'home', label: '工作台', sub: '所有模块的状态总览', icon: DefaultIcon, locked: true },
  modules: [],
  groups: [],
}

let configured = false

export function configureShellModules(c: ShellModulesConfig) {
  config = { ...c }
  configured = true
}

/** Whether a distribution configured the table (createWorkbenchApp derives it otherwise). */
export function shellModulesConfigured(): boolean {
  return configured
}

export function shellModules(): ShellModulesConfig {
  return config
}

export function shellHomeModule(): ShellModuleMeta {
  return config.home
}

export function shellModuleGroups(): string[] {
  return config.groups || []
}

export function shellModuleById(id: string): ShellModuleMeta | undefined {
  if (id === config.home.id) return config.home
  return config.modules.find((m) => m.id === id)
}

/** Builtin module IDs, home first. */
export function builtinModuleIds(): string[] {
  return [config.home.id, ...config.modules.map((m) => m.id)]
}

export function connectorMeta(id: string): ShellConnectorMeta | undefined {
  return config.connectors?.[id]
}

export function fallbackConnectorMeta(): ShellConnectorMeta {
  return config.fallbackConnector || { icon: DefaultIcon, color: 'bg-muted shadow-sm', sub: '外部工具' }
}

export function connectorGroup(): string | undefined {
  return config.connectorGroup ?? config.groups?.[0]
}

export function extensionGroup(): string | undefined {
  return config.extensionGroup ?? config.groups?.[config.groups.length - 1]
}

export function isHiddenConnector(id: string): boolean {
  return !!config.hiddenConnectors?.includes(id)
}

/** Modules without a rail entry that report under their own ID. */
export function summaryOnlyModules(): Record<string, ShellModuleMeta> {
  return config.summaryOnly || {}
}

/** Extra search keywords of a module or connector ID. */
export function moduleKeywords(id: string): string[] {
  return shellModuleById(id)?.keywords || config.keywords?.[id] || []
}

/** Whether a module has pages to show: it is enabled itself, or a module merged into it is. */
export function modulePageEnabled(id: string, enabled: (id: string) => boolean): boolean {
  return enabled(id) || config.modules.some((m) => m.mergedInto === id && enabled(m.id))
}

/** Sorts entries by group order; entries of unlisted groups (or none) come last, in their order. */
export function sortByGroup<T extends { group?: string }>(items: T[]): T[] {
  const groups = shellModuleGroups()
  const out: T[] = []
  for (const g of groups) {
    for (const m of items) if (m.group === g) out.push(m)
  }
  for (const m of items) if (!m.group || !groups.includes(m.group)) out.push(m)
  return out
}

/** ⌘K tags of every known ID: module tags (or labels), then the table's extra tags. */
export function paletteTags(): Record<string, string> {
  const out: Record<string, string> = {}
  for (const m of [config.home, ...config.modules]) out[m.id] = m.tag || m.label
  return { ...out, ...(config.tags || {}) }
}
