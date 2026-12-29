"use client"

import { useEffect, useRef, useState } from "react"
import { useSession } from "next-auth/react"
import { Button } from "@/components/ui/button"
import { expectedScope } from "@/lib/expected-scope"
import { watchMemory } from "@/lib/memory-version"
import { useRole } from "@/hooks/use-role"
import {
  attributes, correctCustomerEvidence, forgetCustomerEvidence, getCustomerEvidence, validCorrectionValue,
  validRevision, verifyPaymentHandoff,
  type Evidence, type ForgetReceipt, type Matched, type Source, type Supported,
} from "@/lib/api/customer-memory"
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
  const scope = expectedScope(user)
  const [revision, setRevision] = useState(0)
  useEffect(() => {
    if (tenantId) return watchMemory(tenantId, () => setRevision(n => n + 1), true)
  }, [tenantId])
  if (process.env.NEXT_PUBLIC_MEMORUS_REVIEW !== "true" ||
    session?.status !== "authenticated" || !user?.id?.trim() || !known || role !== "owner" ||
    !scope || !tenantId?.trim() || tenantId !== customer.tenant_id || !customer.id?.trim()) return null

  return <Lookup key={JSON.stringify([scope, customer.id, revision])} scope={scope} tenantId={tenantId} customer={customer} />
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

function ChatResetNotice() {
  return (
    <p className="text-xs text-muted-foreground">
      提交后，本浏览器中这家门店的 AI 对话会清空，避免继续引用旧信息。即使未收到回执，对话也不会恢复。
    </p>
  )
}

function Correction({
  customer, attribute, current, submit,
}: {
  customer: CustomerItem
  attribute: keyof typeof attributes
  current: Matched
  submit: (value: string) => void
}) {
  const [draft, setDraft] = useState<string | null>(null)
  const [reviewing, setReviewing] = useState(false)
  if (draft === null) {
    return (
      <Button type="button" variant="outline" className="min-h-11" onClick={() => setDraft("")}>
        更正记忆
      </Button>
    )
  }
  const valid = validCorrectionValue(draft) && draft !== current.value
  return (
    <div className="space-y-2 rounded-md border p-3">
      <h4 className="break-words font-medium">{customer.name} · {attributes[attribute]}</h4>
      <p className="whitespace-pre-wrap break-words">原值　{current.value}</p>
      {reviewing ? (
        <>
          <p className="whitespace-pre-wrap break-words font-medium">新值　{draft}</p>
          <p className="text-xs text-muted-foreground">确认后更新这位客户的当前记忆。已有订单保持不变。</p>
          <ChatResetNotice />
        </>
      ) : (
        <>
          <label className="block">
            新值
            <textarea
              className="mt-1 min-h-11 w-full resize-y rounded-md border bg-background p-2"
              rows={2}
              aria-invalid={draft.length > 0 && !valid}
              autoComplete="off"
              value={draft}
              onChange={(event) => setDraft(event.currentTarget.value)}
            />
          </label>
          <p className="text-xs text-muted-foreground">
            {Array.from(draft).length} / 200　{draft === current.value ? "请输入与原值不同的内容。"
              : draft && !valid ? "请检查长度、首尾空格、换行或无效字符。" : "仅限单行，首尾不留空格。"}
          </p>
        </>
      )}
      <div className="flex flex-wrap gap-2">
        <Button type="button" variant="outline" className="min-h-11" onClick={() => { setDraft(null); setReviewing(false) }}>
          取消
        </Button>
        {reviewing ? (
          <>
            <Button type="button" variant="outline" className="min-h-11" onClick={() => setReviewing(false)}>修改</Button>
            <Button type="button" className="min-h-11" disabled={!valid} onClick={() => submit(draft)}>确认更正</Button>
          </>
        ) : (
          <Button type="button" className="min-h-11" disabled={!valid} onClick={() => setReviewing(true)}>核对更正</Button>
        )}
      </div>
    </div>
  )
}

// Request deadlines are independent of the one-minute proof lifetime.
// Release the UI even if the transport ignores abort. A late completion
// must never release the next request or publish its predecessor's proof.
function startRequest(request: { current: AbortController | null }, onTimeout: () => void) {
  const controller = new AbortController()
  request.current = controller
  const deadline = window.setTimeout(() => {
    if (request.current !== controller) return
    controller.abort()
    onTimeout()
  }, 10_000)

  function finish() {
    window.clearTimeout(deadline)
    controller.signal.removeEventListener("abort", finish)
    if (request.current === controller) request.current = null
  }
  controller.signal.addEventListener("abort", finish)
  return { controller, finish }
}

function Handoff({ scope, tenantId, customer }: { scope: string; tenantId: string; customer: CustomerItem }) {
  const [code, setCode] = useState("")
  const [state, setState] = useState<Supported | "loading" | "empty" | "lost" | "stale" | "denied" | "error" | "timeout" | null>(null)
  const request = useRef<AbortController | null>(null)
  const expiry = useRef<number | undefined>(undefined)

  function clear() {
    window.clearTimeout(expiry.current)
    request.current?.abort()
    request.current = null
    setState(null)
    setCode("")
  }

  useEffect(() => {
    function hide() { if (document.hidden) clear() }
    window.addEventListener("blur", clear)
    window.addEventListener("pagehide", clear)
    document.addEventListener("visibilitychange", hide)
    return () => {
      window.clearTimeout(expiry.current)
      request.current?.abort()
      window.removeEventListener("blur", clear)
      window.removeEventListener("pagehide", clear)
      document.removeEventListener("visibilitychange", hide)
    }
  }, [])

  async function verify(claim = false) {
    if ((!claim && !validRevision(code)) || request.current || document.hidden) return
    const { controller, finish } = startRequest(request, () => setState(claim ? "lost" : "timeout"))
    setCode("")
    setState("loading")
    window.clearTimeout(expiry.current)
    expiry.current = window.setTimeout(clear, 60_000)
    try {
      const result = await verifyPaymentHandoff(scope, tenantId, customer.id, claim ? null : code, controller.signal)
      if (!controller.signal.aborted) setState(result.status === "supported" ? result : claim ? "empty" : "stale")
    } catch (error) {
      if (!controller.signal.aborted) {
        setState(error instanceof ApiError && [401, 403].includes(error.status) ? "denied" : claim ? "lost" : "error")
      }
    } finally {
      finish()
    }
  }

  const invalid = !!code && !validRevision(code)
  return (
    <div className="space-y-3">
      <p className="break-words text-sm">核对{customer.name}的付款偏好，仅供参考，不会发起收款。</p>
      {process.env.NEXT_PUBLIC_MEMORUS_INBOX === "true" && (
        <div className="space-y-1">
          <Button type="button" className="min-h-11 w-full" disabled={!!code || state === "loading"}
            onClick={() => void verify(true)}>领取并核验 Forge 交接</Button>
          <p className="text-xs text-muted-foreground">发送后两分钟内可领取一次。已有交接码也可以在下方手动核验。</p>
        </div>
      )}
      <label className="block text-sm">
        交接码
        <input
          type="password" autoComplete="off" spellCheck={false} value={code}
          placeholder="粘贴 64 位交接码" aria-invalid={invalid}
          className="mt-1 block min-h-11 w-full rounded-md border border-input bg-background px-3"
          onChange={(event) => {
            const next = event.currentTarget.value
            clear()
            setCode(next)
            expiry.current = window.setTimeout(clear, 60_000)
          }}
          onKeyDown={(event) => {
            if (event.key === "Enter") {
              event.preventDefault()
              void verify()
            }
          }}
        />
      </label>
      {invalid && <p className="text-sm text-destructive">请粘贴完整的 64 位交接码，仅含数字和小写字母 a 至 f。</p>}
      <Button type="button" className="min-h-11 w-full" disabled={!validRevision(code) || state === "loading"} onClick={() => void verify()}>
        {state === "loading" ? "核验中…" : "核验付款方式"}
      </Button>
      <div role="status" className="space-y-2 text-sm empty:hidden">
        {state === "empty" && <p>暂无可领取的交接，请确认客户或请发送方重新发送。</p>}
        {state === "lost" && <p>未能确认领取结果，交接可能已被领取。请联系发送方核实。</p>}
        {state === "stale" && <p>交接已失效，请向发送方重新确认。</p>}
        {state === "denied" && <p>无权核验，请确认店主身份。</p>}
        {state === "timeout" && <p>核验超时，请重新粘贴交接码后再试。</p>}
        {state === "error" && <p>核验失败，请检查网络和服务后重新粘贴交接码。</p>}
        {state && typeof state === "object" && (
          <div className="space-y-2 rounded-md bg-muted/50 p-3">
            <p className="text-xs text-muted-foreground">本次已核实的付款方式</p>
            <p className="break-words font-medium">{state.value}</p>
            <p className="break-all text-xs text-muted-foreground">证据编号 <code>{state.evidence_id}</code></p>
          </div>
        )}
      </div>
    </div>
  )
}

function ForgetReview({ tenantId, customer, attribute, cancel, confirm }: {
  tenantId: string
  customer: CustomerItem
  attribute: keyof typeof attributes
  cancel: () => void
  confirm: () => void
}) {
  const [accepted, setAccepted] = useState(false)
  return (
    <fieldset className="min-w-0 space-y-3 rounded-md border border-destructive/40 p-3">
      <legend className="px-1 font-medium">核对删除范围</legend>
      <p className="break-words font-medium">{customer.name} · {attributes[attribute]}</p>
      <div className="space-y-1 break-all text-xs text-muted-foreground">
        <p>门店编号 {tenantId}</p>
        <p>客户编号 {customer.id}</p>
      </div>
      <p>将删除此属性的全部在线版本，包括历史记录和确认前新增的版本。无法撤销。</p>
      <p className="text-xs text-muted-foreground">不影响订单、客户档案或其他属性。备份和外部副本需另行处理。</p>
      <ChatResetNotice />
      <label className="flex min-h-11 cursor-pointer items-center gap-2">
        <input type="checkbox" className="size-5 shrink-0" checked={accepted}
          onChange={(event) => setAccepted(event.currentTarget.checked)} />
        我已核对客户和属性，确认删除全部版本
      </label>
      <div className="flex flex-wrap gap-2">
        <Button type="button" variant="outline" className="min-h-11" onClick={cancel}>取消删除</Button>
        <Button type="button" variant="destructive" className="min-h-11" disabled={!accepted}
          onClick={() => { if (accepted) confirm() }}>确认删除全部版本</Button>
      </div>
    </fieldset>
  )
}

type Result = ForgetReceipt | "confirm-forget" | "forgetting" | "forget-unknown" | Evidence | Source | (Supported & { verified: true }) | "loading" | "saving" | "unknown" | "denied" | "error" | "timeout" | null

function Lookup({ scope, tenantId, customer }: { scope: string; tenantId: string; customer: CustomerItem }) {
  const customerId = customer.id
  const [handoff, setHandoff] = useState(false)
  const [attribute, setAttribute] = useState<keyof typeof attributes | "">("")
  const [result, setResult] = useState<Result>(null)
  const request = useRef<AbortController | null>(null)

  const busy = result === "saving" || result === "forgetting"
  const expiry = useRef<number | undefined>(undefined)

  function clearResult() {
    window.clearTimeout(expiry.current)
    request.current?.abort()
    request.current = null
    setResult((previous) => previous === "forgetting" || previous === "forget-unknown"
      ? "forget-unknown" : previous === "saving" ? "unknown" : null)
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

  async function forget() {
    if (!attribute || request.current || document.hidden || result !== "confirm-forget") return
    const { controller, finish } = startRequest(request, () => setResult("forget-unknown"))
    setResult("forgetting")
    try {
      const receipt = await forgetCustomerEvidence(scope, tenantId, customerId, attribute, controller.signal)
      if (!controller.signal.aborted) setResult(receipt)
    } catch (error) {
      if (controller.signal.aborted) return
      const denied = error instanceof ApiError && [401, 403].includes(error.status)
      setResult(denied ? "denied" : "forget-unknown")
    } finally {
      finish()
    }
  }

  async function review(expected?: Supported | { current: Matched; value: string }) {
    if (!attribute || request.current || document.hidden) return
    if (!expected) window.clearTimeout(expiry.current)
    const saving = expected && "current" in expected
    const { controller, finish } = startRequest(request, () => setResult(saving ? "unknown" : "timeout"))
    setResult(saving ? "saving" : "loading")
    try {
      const response = saving
        ? await correctCustomerEvidence(scope, tenantId, customerId, attribute, expected.current, expected.value, controller.signal)
        : await getCustomerEvidence(scope, tenantId, customerId, attribute, controller.signal, expected)
      if (controller.signal.aborted) return
      // Reading the source must neither extend the snapshot nor revive it after expiry.
      if (!expected) expiry.current = window.setTimeout(clearResult, 60_000)
      setResult(response)
    } catch (error) {
      if (controller.signal.aborted) return
      const denied = error instanceof ApiError && [401, 403].includes(error.status)
      setResult(denied ? "denied" : saving ? "unknown" : "error")
    } finally {
      finish()
    }
  }

  return (
    <section aria-label="客户记忆" className="mt-2 space-y-3 border-t pt-4">
      <div>
        <div className="flex items-center justify-between gap-2">
          <h3 className="font-medium">客户记忆</h3>
          {process.env.NEXT_PUBLIC_MEMORUS_HANDOFF === "true" && (
            <Button type="button" variant="outline" className="min-h-11" disabled={busy}
              onClick={() => { clearResult(); setHandoff(!handoff) }}>
              {handoff ? "返回查询" : "核验交接"}
            </Button>
          )}
        </div>
        <p className="mt-1 text-xs text-muted-foreground">仅店主可查。结果将在一分钟后或离开窗口时隐藏。</p>
      </div>
      {handoff ? <Handoff scope={scope} tenantId={tenantId} customer={customer} /> : <>
      <div className="flex items-center gap-2">
        <select
          aria-label="记忆属性"
          className="h-9 min-w-0 flex-1 rounded-md border border-input bg-background px-2 text-sm focus-visible:ring-2 focus-visible:ring-ring"
          value={attribute}
          disabled={busy}
          onChange={(event) => {
            clearResult()
            const value = event.target.value
            setResult(null)
            setAttribute(Object.hasOwn(attributes, value) ? value as keyof typeof attributes : "")
          }}
        >
          <option value="">请选择属性</option>
          {Object.entries(attributes).map(([id, label]) => <option key={id} value={id}>{label}</option>)}
        </select>
        <Button size="sm" type="button" disabled={!attribute || result === "loading" || busy || result === "confirm-forget"} onClick={() => review()}>
          {result === "forgetting" ? "删除中…" : result === "saving" ? "核实中…" : result === "loading" ? "查询中…" : result ? "重新查询" : "查询"}
        </Button>
      </div>
      <div role="status" className="empty:hidden">
        {result === "forgetting" && <p>正在删除全部在线版本，请勿重复提交。</p>}
        {result === "forget-unknown" && <p>删除结果未核实。请重新查询并核对审计记录，避免重复删除。</p>}
        {result && typeof result === "object" && result.status === "online_checked" && (
          <div className="space-y-2 rounded-md bg-muted/50 p-3">
            <p className="break-words font-medium">{customer.name} · {attribute && attributes[attribute]}</p>
            <p>{result.erased > 0 ? `已删除 ${result.erased} 条在线记忆。` : "在线核查完成，没有可删除的记录。"}</p>
            {!result.audit_recorded && <p className="text-destructive">审计记录未写入，请联系管理员核对。无需再次删除。</p>}
            {result.receipt_sha256 && <p className="break-all text-xs">回执摘要 <code>{result.receipt_sha256}</code></p>}
            <p className="text-xs text-muted-foreground">仅核查在线记忆。备份和外部副本需另行处理。</p>
          </div>
        )}
        {result === "saving" && <p>正在更正并核实，请勿重复提交。</p>}
        {result === "unknown" && <p>更正结果未核实，请重新查询后再决定，避免重复提交。</p>}
        {result === "denied" && <p className="text-destructive">无法查看，请确认登录状态和店主权限。</p>}
        {result === "timeout" && <p>查询超时，暂时无法核实。请重新查询。</p>}
        {result === "error" && <p className="text-destructive">暂时无法核实，请稍后重试。</p>}
        {result && typeof result === "object" && result.status !== "online_checked" && (result.status === "supported" || result.status === "matched" ? (
          <div className="space-y-2 rounded-md bg-muted/50 p-3">
            {"verified" in result && <p>已更正并核实。</p>}
            <p className="whitespace-pre-wrap break-words font-medium">{result.value}</p>
            <p className="break-all text-xs text-muted-foreground">证据编号 <code>{result.evidence_id}</code></p>
            {result.status === "supported" ? (
              <Button type="button" variant="outline" className="min-h-11" onClick={() => review(result)}>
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
      {process.env.NEXT_PUBLIC_MEMORUS_FORGET === "true" && attribute && (
        result === "confirm-forget"
          ? <ForgetReview tenantId={tenantId} customer={customer} attribute={attribute}
              cancel={clearResult} confirm={() => void forget()} />
          : result && typeof result === "object" && result.status !== "online_checked" && result.status !== "changed" && (
            <Button type="button" variant="outline" className="min-h-11 text-destructive"
              onClick={() => setResult("confirm-forget")}>删除此属性的记忆</Button>
          )
      )}
      {process.env.NEXT_PUBLIC_MEMORUS_CORRECT === "true" && attribute &&
        result && typeof result === "object" && result.status === "matched" &&
        validCorrectionValue(result.value) && (
          <Correction
            customer={customer}
            attribute={attribute}
            current={result}
            submit={(value) => review({ current: result, value })}
          />
        )}
      </>}
    </section>
  )
}
