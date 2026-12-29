import { AI_HISTORY_KEY } from "./device-keys"

// Chat text has no reliable per-fact provenance. Retire the affected shop's
// transcript without guessing which answer paraphrased the changed fact.
const prefix = "tally:memory-version:"
const changed = "tally:memory-changed"
const fallback = new Map<string, string>()

export function memoryVersion(shop: string): string {
  if (fallback.has(shop)) return fallback.get(shop)!
  try {
    return window.localStorage.getItem(prefix + shop) ?? ""
  } catch {
    return ""
  }
}

export function watchMemory(shop: string, refresh: () => void, remoteOnly = false) {
  function storage(event: StorageEvent) {
    if (event.key === prefix + shop || event.key === null) {
      fallback.delete(shop)
      refresh()
    }
  }
  function local(event: Event) {
    if ((event as CustomEvent).detail === shop) refresh()
  }
  if (!remoteOnly) window.addEventListener(changed, local)
  window.addEventListener("storage", storage)
  window.addEventListener("pageshow", refresh)
  return () => {
    window.removeEventListener(changed, local)
    window.removeEventListener("storage", storage)
    window.removeEventListener("pageshow", refresh)
  }
}

function retire(shop: string) {
  // A change marker is not an authentication token. getRandomValues also
  // works on local development origins without randomUUID.
  const version = crypto.getRandomValues(new Uint32Array(4)).join("-")
  try {
    window.localStorage.setItem(prefix + shop, version)
    fallback.delete(shop)
  } catch {
    fallback.set(shop, version)
  }
  try {
    const raw = window.localStorage.getItem(AI_HISTORY_KEY)
    if (raw && JSON.parse(JSON.parse(raw).scope)[1] === shop) {
      window.localStorage.removeItem(AI_HISTORY_KEY)
    }
  } catch {
    // An unavailable or unreadable slot is never used for recall.
  }
  window.dispatchEvent(new CustomEvent(changed, { detail: shop }))
}

// Retire both the snapshot before dispatch and anything fetched while the
// mutation was in flight. Losing the reply does not exclude a committed write.
export async function withMemoryChange<T>(shop: string, send: () => Promise<T>) {
  retire(shop)
  try {
    return await send()
  } finally {
    retire(shop)
  }
}
