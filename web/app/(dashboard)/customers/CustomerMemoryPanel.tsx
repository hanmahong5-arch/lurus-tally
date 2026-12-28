"use client"

import { useEffect, useRef, useState } from "react"
import { useSession } from "next-auth/react"
import { Button } from "@/components/ui/button"
import { useRole } from "@/hooks/use-role"
import { attributes, getCustomerEvidence, type Evidence } from "@/lib/api/customer-memory"
import type { CustomerItem } from "@/lib/api/customers"
import { ApiError } from "@/lib/api/errors"

const reasons = {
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

function Lookup({ tenantId, customerId }: { tenantId: string; customerId: string }) {
  const [attribute, setAttribute] = useState<keyof typeof attributes | "">("")
  const [result, setResult] = useState<Evidence | "loading" | "denied" | "error" | null>(null)
  const request = useRef<AbortController | null>(null)

  function clearResult() {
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
      request.current?.abort()
      window.removeEventListener("blur", clearResult)
      window.removeEventListener("pagehide", clearResult)
      document.removeEventListener("visibilitychange", visibilityChanged)
    }
  }, [])

  // This is a snapshot, not a subscription to revocation or deletion events.
  useEffect(() => {
    if (!result || typeof result !== "object") return
    const timeout = window.setTimeout(() => setResult(current => current === result ? null : current), 60_000)
    return () => window.clearTimeout(timeout)
  }, [result])

  async function lookup() {
    if (!attribute || request.current || document.hidden) return
    const controller = new AbortController()
    request.current = controller
    setResult("loading")
    try {
      const response = await getCustomerEvidence(tenantId, customerId, attribute, controller.signal)
      if (!controller.signal.aborted) setResult(response)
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
        <Button size="sm" type="button" disabled={!attribute || result === "loading"} onClick={lookup}>
          {result === "loading" ? "查询中…" : result ? "重新查询" : "查询"}
        </Button>
      </div>
      <div role="status" className="empty:hidden">
        {result === "denied" && <p className="text-destructive">无法查看，请确认登录状态和店主权限。</p>}
        {result === "error" && <p className="text-destructive">暂时无法核实，请稍后重试。</p>}
        {result && typeof result === "object" && (result.status === "supported" ? (
          <div className="space-y-2 rounded-md bg-muted/50 p-3">
            <p className="whitespace-pre-wrap break-words font-medium">{result.value}</p>
            <p className="break-all text-xs text-muted-foreground">证据编号 <code>{result.evidence_id}</code></p>
          </div>
        ) : <p className="text-muted-foreground">{reasons[result.status]}</p>)}
      </div>
    </section>
  )
}
