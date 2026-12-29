"use client"

import { scopeHeaders } from "@/lib/expected-scope"
import { useCallback, useEffect, useState } from "react"

/**
 * Whether the AI assistant can be used by this shop, learned from a cheap GET
 * on mount instead of from the first failed question.
 *
 *   - 503 { error: "ai_not_configured" } : the service has no AI wired
 *   - 403 { error: "ai_not_entitled" }   : the shop's plan does not include it
 *
 * Both show the same friendly empty state (with an upgrade entry for the
 * second). Other 401/403 responses hide the transcript. Network failures
 * stay unknown and allow a fresh question without cached history.
 */
type Unavailable = "not_configured" | "not_entitled" | "denied"
export type AIAvailability = "unknown" | "available" | Unavailable

// Both chat surfaces may be mounted. A revoked grant applies to both.
const unavailableEvent = "tally:ai-unavailable"

export const AI_NOT_CONFIGURED_ERR = "ai_not_configured"
export const AI_NOT_ENTITLED_ERR = "ai_not_entitled"

const PROBE_URL = "/api/proxy/ai/plans?status=pending"

/** Maps an AI error code (HTTP body `error`) to an unavailable state, or null. */
export function unavailableReason(code: string | undefined | null): "not_configured" | "not_entitled" | null {
  if (code === AI_NOT_CONFIGURED_ERR) return "not_configured"
  if (code === AI_NOT_ENTITLED_ERR) return "not_entitled"
  return null
}

/** Calls the probe once and classifies the answer. Never throws. */
export async function probeAIAvailability(scope: string, signal?: AbortSignal): Promise<AIAvailability> {
  try {
    const resp = await fetch(PROBE_URL, { method: "GET", headers: scopeHeaders(scope), signal, cache: "no-store", redirect: "error" })
    // An HTML sign-in page or an accepted request cannot authorize a cached transcript.
    if (resp.ok) {
      const data = await resp.json().catch(() => null)
      return resp.status === 200 && !resp.redirected && Array.isArray(data?.items) ? "available" : "unknown"
    }
    const body = (await resp.json().catch(() => ({}))) as { error?: string }
    return unavailableReason(body?.error) ?? ([401, 403].includes(resp.status) ? "denied" : "unknown")
  } catch {
    return "unknown"
  }
}

/**
 * useAIAvailability probes once on mount. `markUnavailable` lets a failed send
 * (the probe raced a plan change, say) flip the same state.
 */
export function useAIAvailability(scope: string): {
  availability: AIAvailability
  markUnavailable: (reason: Unavailable) => void
} {
  const [availability, setAvailability] = useState<AIAvailability>("unknown")
  const markUnavailable = useCallback((reason: Unavailable) => {
    window.dispatchEvent(new CustomEvent(unavailableEvent, { detail: reason }))
  }, [])

  useEffect(() => {
    const ctrl = new AbortController()
    function block(event: Event) {
      const reason = (event as CustomEvent).detail
      if (reason === "denied" || reason === "not_entitled" || reason === "not_configured") {
        setAvailability(reason)
      }
    }
    window.addEventListener(unavailableEvent, block)
    probeAIAvailability(scope, ctrl.signal).then((a) => {
      if (ctrl.signal.aborted) return
      if (a === "unknown" || a === "available") setAvailability((prev) => prev === "unknown" ? a : prev)
      else markUnavailable(a)
    })
    return () => {
      ctrl.abort()
      window.removeEventListener(unavailableEvent, block)
    }
  }, [markUnavailable, scope])

  return { availability, markUnavailable }
}
