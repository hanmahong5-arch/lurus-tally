import { useEffect, useLayoutEffect, useRef, useState, useSyncExternalStore } from "react"
import { useSession } from "next-auth/react"
import { AI_HISTORY_KEY, SIGNOUT_SIGNAL_KEY } from "@/lib/device-keys"
import { expectedScope } from "@/lib/expected-scope"
import { memoryVersion, watchMemory } from "@/lib/memory-version"
import type { AIAvailability } from "./ai-availability"
import type { UIMessage } from "./MessageList"

export function useChatScope() {
  const session = useSession()
  const user = session?.data?.user
  const scope = expectedScope(user)
  const shop = user?.tenantId ?? ""
  const version = useSyncExternalStore(
    notify => watchMemory(shop, notify), () => memoryVersion(shop), () => "",
  )
  const [signedOut, setSignedOut] = useState(false)
  useEffect(() => {
    function signOut(event: StorageEvent) {
      if (event.key === SIGNOUT_SIGNAL_KEY || event.key === null) setSignedOut(true)
    }
    window.addEventListener("storage", signOut)
    return () => window.removeEventListener("storage", signOut)
  }, [])
  if (signedOut || session?.status !== "authenticated" || !scope) return null
  return { scope, shop, version }
}

export type ChatBinding = NonNullable<ReturnType<typeof useChatScope>>

// Keep a single device slot so existing sign-out cleanup also removes scoped
// history. Never adopt old unscoped data or restore live recall indicators.
function storedMessage({ role, content, plans }: UIMessage): UIMessage {
  return { role, content, plans }
}

function loadHistory(scope: string, version: string): UIMessage[] {
  try {
    const raw = window.localStorage.getItem(AI_HISTORY_KEY)
    const saved = raw && JSON.parse(raw)
    return saved?.scope === scope && (saved.version ?? "") === version ? saved.messages.map(storedMessage) : []
  } catch {
    return []
  }
}

export function clearHistoryStorage() {
  try {
    window.localStorage.removeItem(AI_HISTORY_KEY)
  } catch {
    // The live conversation can still be cleared when storage is disabled.
  }
}

export function useChatHistory({ scope, shop, version }: ChatBinding, availability: AIAvailability) {
  const [messages, setMessages] = useState<UIMessage[]>([])
  const cancelRef = useRef<(() => void) | null>(null)
  useLayoutEffect(() => () => { cancelRef.current?.() }, [])

  // Do not display or send a cached transcript while the entitlement probe
  // is unresolved. A late probe must not overwrite a new live conversation.
  useEffect(() => {
    if (availability === "available") {
      const saved = loadHistory(scope, version)
      if (saved.length) setMessages((prev) => prev.length ? prev : saved)
    } else if (availability !== "unknown") {
      cancelRef.current?.()
      setMessages([])
      clearHistoryStorage()
    }
  }, [scope, version, availability])

  useEffect(() => {
    if (memoryVersion(shop) !== version || availability !== "available" || !messages.length || messages.some((m) => m.isStreaming)) return
    try {
      const recent = messages.slice(-50).map(storedMessage)
      window.localStorage.setItem(AI_HISTORY_KEY, JSON.stringify({ scope, version, messages: recent }))
    } catch {
      // Chat remains available if browser storage is disabled or full.
    }
  }, [scope, shop, version, messages, availability])
  return { messages, setMessages, cancelRef }
}

export function promptHistory(messages: UIMessage[]) {
  return messages.filter((m) => !m.isStreaming).map(({ role, content }) => ({ role, content }))
}
