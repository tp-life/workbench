import { shellApi } from './host'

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

function tokenFetch<T>(path: string, init?: RequestInit): Promise<T> {
  return shellApi<T>(path, init)
}

/** Client for the kernel /api/api-tokens routes. */
export const tokenApi = {
  list: () => tokenFetch<{ tokens: APIToken[] }>('/api/api-tokens').then((r) => r.tokens || []),
  scopes: () => tokenFetch<{ scopes: APITokenScope[]; extension_scopes?: string[]; prefix: string }>('/api/api-tokens/scopes'),
  create: (name: string, scopes: string[]) =>
    tokenFetch<{ token: APIToken; secret: string }>('/api/api-tokens', { method: 'POST', body: JSON.stringify({ name, scopes }) }),
  revoke: (id: string) => tokenFetch<{ ok: boolean }>(`/api/api-tokens/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  /** Same as revoke (the flagship's name). */
  remove: (id: string) => tokenFetch<{ ok: boolean }>(`/api/api-tokens/${encodeURIComponent(id)}`, { method: 'DELETE' }),
}
