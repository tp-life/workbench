import { useEffect, useRef, useSyncExternalStore } from 'react'

/*
 * The ⌘K palette's sources: static command lists and async search providers, each registered
 * under a group (usually the module ID). Any part of the UI registers; the palette reads them all.
 */

export interface ShellCommand {
  id: string
  category: string
  title: string
  sub?: string
  /** Extra search terms (IDs, aliases, pinyin, group names) matched by the palette. */
  keywords?: string[]
  /** Optional right-side badge overriding the default cross-module tag. */
  badge?: string
  icon: any
  /** Module the command belongs to; the shell switches to it before running. */
  module: string
  run: () => void
}

export type ShellCommandSearch = (query: string, signal: AbortSignal) => Promise<ShellCommand[]>

export interface CommandRegistrySnapshot {
  commands: Record<string, ShellCommand[]>
  searches: Record<string, ShellCommandSearch>
}

let snapshot: CommandRegistrySnapshot = { commands: {}, searches: {} }
const listeners = new Set<() => void>()

function emit() {
  listeners.forEach((fn) => fn())
}

/** Replaces the static command list of a group (the group keeps its place in the palette order). */
export function setCommands(group: string, items: ShellCommand[]) {
  if (snapshot.commands[group] === items) return
  snapshot = { ...snapshot, commands: { ...snapshot.commands, [group]: items } }
  emit()
}

/** Sets (or with null removes) the async search source of a group. */
export function setCommandSearch(group: string, fn: ShellCommandSearch | null) {
  const searches = { ...snapshot.searches }
  if (fn) searches[group] = fn
  else if (group in searches) delete searches[group]
  else return
  snapshot = { ...snapshot, searches }
  emit()
}

function subscribe(cb: () => void) {
  listeners.add(cb)
  return () => {
    listeners.delete(cb)
  }
}

const getSnapshot = () => snapshot

/** Every registered command list and search source. */
export function useCommandRegistry(): CommandRegistrySnapshot {
  return useSyncExternalStore(subscribe, getSnapshot, getSnapshot)
}

/** Registers a group's palette commands, re-registering whenever `items` changes. */
export function useRegisterCommands(group: string, items: ShellCommand[]) {
  useEffect(() => {
    setCommands(group, items)
  }, [group, items])
  useEffect(() => () => setCommands(group, []), [group])
}

/** Registers an async search source; the latest `fn` is always used without re-registering. */
export function useRegisterSearch(group: string, fn: ShellCommandSearch) {
  const ref = useRef(fn)
  ref.current = fn
  useEffect(() => {
    setCommandSearch(group, (q, signal) => ref.current(q, signal))
    return () => setCommandSearch(group, null)
  }, [group])
}
