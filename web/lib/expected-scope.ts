import { normalizeRole, roleCan } from "./roles"

type ScopeUser = {
  id?: string | null
  tenantId?: string | null
  role?: string | null
  isOwner?: boolean | null
}

// Bind the rendered view to the current cookie session at the proxy.
// The scope is a consistency check only. The backend still authorizes each action.
export function expectedScope(user?: ScopeUser | null): string | null {
  const role = normalizeRole(user?.role, user?.isOwner === true)
  if (!user?.id?.trim() || !user.tenantId?.trim() || !roleCan(role, "ai.use")) return null
  return JSON.stringify([user.id, user.tenantId, role])
}

export const EXPECTED_SCOPE_HEADER = "X-Tally-Expected-Scope"

export function scopeHeaders(scope: string): Record<string, string> {
  return { [EXPECTED_SCOPE_HEADER]: encodeURIComponent(scope) }
}
