"use client"

import { useEffect, useRef, useState } from "react"
import { useSession } from "next-auth/react"
import { Button } from "@/components/ui/button"
import { useRole } from "@/hooks/use-role"
import { attributes, getCustomerEvidence, type Evidence, type Source, type Supported } from "@/lib/api/customer-memory"
import type { CustomerItem } from "@/lib/api/customers"
import { ApiError } from "@/lib/api/errors"

const reasons = {
  changed: "记录已变更或失效，请重新查询。",
  missing: "暂无相关记录。",
  ended: "该记录已失效。",
  not_yet: "该记录尚未生效。",
  conflict: "记录相互冲突，请向客户核实。",
  multiple: "有多条记录，无法确定唯一结果。",
  incomplete: "记录不完整，请向客户核实。",
  unstructured: "记录中没有明确的属性值。",
}

export function CustomerMemoryPanel({ customer }: { customer: CustomerItem }) {
  const session = useSession()
  const { known, role } = useRole()
  const user = session?.data?.user
  const tenantId = user?.tenantId
  if (process.env.NEXT_PUBLIC_MEMORUS_REVIEW !== "true" ||
    session?.status !== "authenticated" || !user?.id?.trim() || !known || role !== "owner" ||
    !tenantId?.trim() || tenantId !== customer.tenant_id || !customer.id?.trim()) return null

  return <Lookup key={JSON.stringify([user.id, tenantId, customer.id])} tenantId={tenantId} customerId={customer.id} />
}

function SourceText({ content, value }: { content: string; value: string }) {
  const start = content.indexOf(value)
  if (start < 0 || start !== content.lastIndexOf(value)) return <>{content}</>
  const before = content.slice(0, start)
  const after = content.slice(start + value.length)
  // Don't highlight a partial quantity, such as 20 within 120 or 20.5.
  if ((/^\d/.test(value) && /\d[.,]?$/.test(before)) ||
      (/\d$/.test(value) && /^[.,]?\d/.test(after))) return <>{content}</>
  return <>{before}<mark>{value}</mark>{after}</>
}

function Lookup({ tenantId, customerId }: { tenantId: string; customerId: string }) {
  const [attribute, setAttribute] = useState<keyof typeof attributes | "">("")
  const [result, setResult] = useState<Evidence | Source | "loading" | "denied" | "error" | null>(null)
  const request = useRef<AbortController | null>(null)

  const expiry = useRef<number | undefined>(undefined)

  function clearResult() {
    window.clearTimeout(expiry.current)
    request.current?.abort()
    request.current = null
    setResult(null)
  }

  useEffect(() => {
    function visibilityChanged() {
      if (document.hidden) clearResult()
    }
    window.addEventListener("blur", clearResult)
    window.addEventListener("pagehide", clearResult)
    document.addEventListener("visibilitychange", visibilityChanged)
    return () => {
      window.clearTimeout(expiry.current)
      request.current?.abort()
      window.removeEventListener("blur", clearResult)
      window.removeEventListener("pagehide", clearResult)
      document.removeEventListener("visibilitychange", visibilityChanged)
    }
  }, [])

  async function lookup(expected?: Supported) {
    if (!attribute || request.current || document.hidden) return
    if (!expected) window.clearTimeout(expiry.current)
    const controller = new AbortController()
    request.current = controller
    setResult("loading")
    try {
      const response = await getCustomerEvidence(tenantId, customerId, attribute, controller.signal, expected)
      if (controller.signal.aborted) return
      // Reading the source must neither extend the snapshot nor revive it after expiry.
      if (!expected) expiry.current = window.setTimeout(clearResult, 60_000)
      setResult(response)
    } catch (error) {
      if (controller.signal.aborted) return
      const denied = error instanceof ApiError && [401, 403].includes(error.status)
      setResult(denied ? "denied" : "error")
    } finally {
      if (request.current === controller) request.current = null
    }
  }

  return (
    <section aria-label="客户记忆" className="mt-2 space-y-3 border-t pt-4">
      <div>
        <h3 className="font-medium">客户记忆</h3>
        <p className="mt-1 text-xs text-muted-foreground">仅店主可查。结果将在一分钟后或离开窗口时隐藏。</p>
      </div>
      <div className="flex items-center gap-2">
        <select
          aria-label="记忆属性"
          className="h-9 min-w-0 flex-1 rounded-md border border-input bg-background px-2 text-sm focus-visible:ring-2 focus-visible:ring-ring"
          value={attribute}
          onChange={(event) => {
            clearResult()
            const value = event.target.value
            setAttribute(Object.hasOwn(attributes, value) ? value as keyof typeof attributes : "")
          }}
        >
          <option value="">请选择属性</option>
          {Object.entries(attributes).map(([id, label]) => <option key={id} value={id}>{label}</option>)}
        </select>
        <Button size="sm" type="button" disabled={!attribute || result === "loading"} onClick={() => lookup()}>
          {result === "loading" ? "查询中…" : result ? "重新查询" : "查询"}
        </Button>
      </div>
      <div role="status" className="empty:hidden">
        {result === "denied" && <p className="text-destructive">无法查看，请确认登录状态和店主权限。</p>}
        {result === "error" && <p className="text-destructive">暂时无法核实，请稍后重试。</p>}
        {result && typeof result === "object" && (result.status === "supported" || result.status === "matched" ? (
          <div className="space-y-2 rounded-md bg-muted/50 p-3">
            <p className="whitespace-pre-wrap break-words font-medium">{result.value}</p>
            <p className="break-all text-xs text-muted-foreground">证据编号 <code>{result.evidence_id}</code></p>
            {result.status === "supported" ? (
              <Button type="button" variant="outline" className="min-h-11" onClick={() => lookup(result)}>
                查看来源
              </Button>
            ) : (
              <div className="space-y-1 border-t pt-2">
                <p className="font-medium">记忆原文</p>
                <p className="text-xs text-muted-foreground">可能经过模型整理，请核对内容。</p>
                <blockquote className="whitespace-pre-wrap break-words">
                  <SourceText content={result.content} value={result.value} />
                </blockquote>
                <p className="text-xs text-muted-foreground">
                  生效时间（北京时间） <time dateTime={result.effective_from}>
                    {new Date(result.effective_from).toLocaleString("zh-CN", { timeZone: "Asia/Shanghai", hour12: false })}
                  </time>
                </p>
              </div>
            )}
          </div>
        ) : <p className="text-muted-foreground">{reasons[result.status]}</p>)}
      </div>
    </section>
  )
}
