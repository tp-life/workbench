/*
 * Registry of mounted plugin note blocks that can re-render their snapshot. Kept free of editor
 * imports so the note page can ask for a refresh before publishing without loading Tiptap.
 */
const refreshers = new Set<() => Promise<void>>()

export function addSnapshotRefresher(fn: () => Promise<void>): () => void {
  refreshers.add(fn)
  return () => {
    refreshers.delete(fn)
  }
}

/** Asks every mounted plugin block to refresh its snapshot (3 s bound; on timeout the saved snapshot stays). */
export async function refreshPluginSnapshots(timeoutMs = 3000): Promise<void> {
  if (!refreshers.size) return
  await Promise.race([Promise.allSettled([...refreshers].map((r) => r())), new Promise((res) => setTimeout(res, timeoutMs))])
}
