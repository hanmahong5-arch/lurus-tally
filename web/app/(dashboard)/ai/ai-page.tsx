"use client"

import { useCallback, useEffect, useRef, useState } from "react"

import { MessageList } from "@/components/ai-assistant/MessageList"
import { streamChat, type AIPlan } from "@/lib/api/ai"
import { AINotConfigured } from "@/components/ai-assistant/AINotConfigured"
import { AI_NOT_ENTITLED_ERR, useAIAvailability } from "@/components/ai-assistant/ai-availability"
import { memoryVersion } from "@/lib/memory-version"
import { type ChatBinding, clearHistoryStorage, promptHistory, useChatHistory, useChatScope } from "@/components/ai-assistant/chat-history"
import { Button } from "@/components/ui/button"

const PROMPT_SUGGESTIONS = [
  "本月销售额是多少？",
  "哪些商品库存不足？",
  "上周成交最多的客户是谁？",
  "帮我把所有低库存商品降价 5%",
]

/**
 * Full-page AI assistant. Mirrors the conversation state of the AIDrawer
 * (same scoped browser history) so opening this page picks up where the drawer
 * left off, and vice versa.
 *
 * Layout: header strip + scrollable message list + suggestions + composer.
 * Streaming uses streamChat() with onChunk / onPlan / onDone / onError.
 */
export function AIPage() {
  const binding = useChatScope()
  return binding ? <ScopedAIPage key={JSON.stringify(binding)} binding={binding} /> : null
}

function ScopedAIPage({ binding }: { binding: ChatBinding }) {
  const { scope, shop, version } = binding
  const [input, setInput] = useState("")
  const [isLoading, setIsLoading] = useState(false)
  // Probed once on mount (and flipped by a send that learns the assistant is
  // not enabled): "未开通" shows the empty state and stops all sends.
  const { availability, markUnavailable } = useAIAvailability(scope)
  const notConfigured = availability !== "available" && availability !== "unknown"
  const messagesEndRef = useRef<HTMLDivElement>(null)
  const inputRef = useRef<HTMLTextAreaElement>(null)
  const { messages, setMessages, cancelRef } = useChatHistory(binding, availability)

  useEffect(() => {
    messagesEndRef.current?.scrollIntoView({ behavior: "smooth" })
  }, [messages])

  useEffect(() => {
    inputRef.current?.focus()
  }, [])

  const send = useCallback(
    (text: string) => {
      const q = text.trim()
      if (!q || isLoading || notConfigured || memoryVersion(shop) !== version) return

      setInput("")
      const history = promptHistory(messages)

      setMessages((prev) => {
        const updated = [...prev, { role: "user" as const, content: q }]
        return updated
      })
      setMessages((prev) => [
        ...prev,
        { role: "assistant" as const, content: "", isStreaming: true, plans: [] as AIPlan[] },
      ])
      setIsLoading(true)

      const cancel = streamChat(q, history, {
        onChunk: (chunk) => {
          setMessages((prev) => {
            const updated = [...prev]
            const last = updated[updated.length - 1]
            if (last?.role === "assistant" && last.isStreaming) {
              updated[updated.length - 1] = { ...last, content: last.content + chunk }
            }
            return updated
          })
        },
        onPlan: (plan) => {
          setMessages((prev) => {
            const updated = [...prev]
            const last = updated[updated.length - 1]
            if (last?.role === "assistant") {
              updated[updated.length - 1] = { ...last, plans: [...(last.plans ?? []), plan] }
            }
            return updated
          })
        },
        onDone: (recallStatus) => {
          setIsLoading(false)
          cancelRef.current = null
          setMessages((prev) => {
            const updated = [...prev]
            const last = updated[updated.length - 1]
            if (last?.role === "assistant" && last.isStreaming) {
              updated[updated.length - 1] = { ...last, isStreaming: false, recallStatus }
            }
            return updated
          })
        },
        onNotConfigured: () => {
          setIsLoading(false)
          cancelRef.current = null
          markUnavailable("not_configured")
          // Drop the unanswered turn (user message + empty assistant placeholder).
          setMessages((prev) => {
            const updated = prev.slice(0, -2)
            return updated
          })
        },
        onError: (err) => {
          setIsLoading(false)
          cancelRef.current = null
          if (err === AI_NOT_ENTITLED_ERR || err === "ai_access_denied") {
            // 403 from the plan gate: same empty state, not an error bubble.
            markUnavailable(err === AI_NOT_ENTITLED_ERR ? "not_entitled" : "denied")
            setMessages((prev) => {
              const updated = prev.slice(0, -2)
              return updated
            })
            return
          }
          setMessages((prev) => {
            const updated = [...prev]
            const last = updated[updated.length - 1]
            if (last?.role === "assistant" && last.isStreaming) {
              updated[updated.length - 1] = {
                ...last,
                content: last.content || `错误: ${err}`,
                isStreaming: false,
              }
            }
            return updated
          })
        },
      }, scope)
      cancelRef.current = cancel
    },
    [isLoading, notConfigured, messages, markUnavailable, cancelRef, setMessages, scope, shop, version],
  )

  function handleKey(e: React.KeyboardEvent<HTMLTextAreaElement>) {
    if (e.key === "Enter" && !e.shiftKey) {
      e.preventDefault()
      send(input)
    }
  }

  function clear() {
    cancelRef.current?.()
    setIsLoading(false)
    setMessages([])
    clearHistoryStorage()
  }

  return (
    <div className="flex h-full flex-col">
      <header className="flex items-center justify-between border-b border-border px-6 py-4">
        <div>
          <h1 className="text-xl font-semibold">AI 助手</h1>
          <p className="text-xs text-muted-foreground">
            自然语言问数 + 库存补货 / 调价计划。修改类操作会在执行前出确认卡。
          </p>
        </div>
        {messages.length > 0 && (
          <Button type="button" variant="outline" size="sm" onClick={clear}>
            清空对话
          </Button>
        )}
      </header>

      <div className="flex-1 overflow-y-auto">
        <div className="mx-auto max-w-3xl">
          {notConfigured ? <AINotConfigured reason={availability} /> : <MessageList messages={messages} />}
          <div ref={messagesEndRef} />
        </div>
      </div>

      {messages.length === 0 && (
        <div className="mx-auto w-full max-w-3xl px-4 pb-2">
          <p className="mb-2 text-xs text-muted-foreground">试试这些问题：</p>
          <div className="flex flex-wrap gap-2">
            {PROMPT_SUGGESTIONS.map((p) => (
              <button
                key={p}
                type="button"
                onClick={() => send(p)}
                className="rounded-full border border-border bg-card px-3 py-1.5 text-xs hover:bg-muted"
              >
                {p}
              </button>
            ))}
          </div>
        </div>
      )}

      <div className="border-t border-border bg-background px-4 py-3">
        <div className="mx-auto flex max-w-3xl items-end gap-2">
          <textarea
            ref={inputRef}
            value={input}
            onChange={(e) => setInput(e.target.value)}
            onKeyDown={handleKey}
            rows={1}
            placeholder="问我关于库存、销售、客户的问题..."
            disabled={isLoading || notConfigured}
            className="flex-1 resize-none rounded-lg border border-input bg-transparent px-3 py-2 text-sm transition-colors placeholder:text-muted-foreground/60 focus-visible:border-ring focus-visible:ring-3 focus-visible:ring-ring/50 focus:outline-none disabled:opacity-50"
          />
          <Button type="button" size="lg" onClick={() => send(input)} disabled={isLoading || notConfigured || !input.trim()}>
            {isLoading ? "..." : "发送"}
          </Button>
        </div>
      </div>
    </div>
  )
}
