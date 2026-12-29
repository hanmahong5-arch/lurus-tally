import { scopeHeaders } from "@/lib/expected-scope"
import { withMemoryChange } from "@/lib/memory-version"
import { z } from "zod"
import { apiFetch } from "./client"

// Only Single slots from internal/app/ai/customer_ontology.go.
export const attributes = {
  payment_method: "付款方式",
  settlement: "结账方式",
  delivery_address: "送货地址",
  delivery_time: "送货时间",
  delivery_method: "配送方式",
  packaging: "包装要求",
  contact: "对接人",
  invoice: "发票要求",
  price_terms: "价格约定",
}

const proof = {
  value: z.string().refine((text) => text.trim().length > 0),
  evidence_id: z.uuid().refine((id) => id !== "00000000-0000-0000-0000-000000000000"),
}

const evidence = z.union([
  z.strictObject({
    status: z.literal("supported"),
    ...proof,
  }),
  z.strictObject({
    status: z.enum(["missing", "ended", "not_yet", "conflict", "multiple", "incomplete", "unstructured"]),
  }),
])

const source = z.union([
  z.strictObject({
    status: z.literal("matched"),
    ...proof,
    content: z.string().refine((text) => text.trim().length > 0),
    effective_from: z.iso.datetime({ offset: true }).refine((time) =>
      /T\d{2}:\d{2}:\d{2}/.test(time) && Number.isFinite(Date.parse(time))),
  }),
  z.strictObject({ status: z.literal("changed") }),
])

export type Evidence = z.infer<typeof evidence>
export type Supported = Extract<Evidence, { status: "supported" }>
export type Source = z.infer<typeof source>

export async function getCustomerEvidence(
  scope: string, tenantId: string, customerId: string, attribute: keyof typeof attributes, signal: AbortSignal,
  expected?: Supported,
): Promise<Evidence | Source> {
  const route = expected ? "source" : "evidence"
  const data = await apiFetch<unknown>("/ai/customer-memory/" + route, {
    method: "POST",
    tenantId,
    headers: scopeHeaders(scope),
    body: JSON.stringify({
      customer_id: customerId, attribute, expected_shop_id: tenantId,
      expected_evidence_id: expected?.evidence_id,
    }),
    cache: "no-store",
    idempotencyKey: null,
    silent: true,
    signal,
  })
  if (!expected) return evidence.parse(data)
  const fresh = source.parse(data)
  if (fresh.status === "matched" &&
    (fresh.evidence_id !== expected.evidence_id || fresh.value !== expected.value)) {
    return { status: "changed" }
  }
  return fresh
}

export type Matched = Extract<Source, { status: "matched" }>
const correction = z.union([
  z.strictObject({ status: z.literal("changed") }),
  z.strictObject({ status: z.literal("applied"), evidence_id: proof.evidence_id }),
])

export function validCorrectionValue(value: string) {
  const chars = Array.from(value)
  return chars.length > 0 && chars.length <= 200 && value === value.trim() &&
    chars.every((char) => {
      const code = char.codePointAt(0)!
      return code >= 32 && (code < 127 || code > 159) &&
        (code < 0xd800 || code > 0xdfff) && code !== 0xfffd
    })
}

// Never replay the write. Only disclose a fresh read matching its new receipt.
export async function correctCustomerEvidence(
  scope: string, tenantId: string, customerId: string, attribute: keyof typeof attributes,
  expected: Matched, value: string, signal: AbortSignal,
) {
  if (process.env.NEXT_PUBLIC_MEMORUS_CORRECT !== "true" ||
    !validCorrectionValue(expected.value) || !validCorrectionValue(value) || value === expected.value) {
    throw new Error("Invalid correction")
  }
  signal.throwIfAborted()
  const receipt = correction.parse(await withMemoryChange(tenantId, () => apiFetch<unknown>("/ai/customer-memory/correct", {
    method: "POST",
    tenantId,
    headers: scopeHeaders(scope),
    body: JSON.stringify({
      customer_id: customerId, attribute, expected_shop_id: tenantId,
      expected_evidence_id: expected.evidence_id, expected_value: expected.value,
      value, confirm: "correct_current",
    }),
    cache: "no-store",
    idempotencyKey: null,
    silent: true,
    signal,
  })))
  signal.throwIfAborted()
  if (receipt.status === "changed") return receipt
  if (receipt.evidence_id === expected.evidence_id) throw new Error("Unchanged receipt")
  const fresh = await getCustomerEvidence(scope, tenantId, customerId, attribute, signal)
  if (fresh.status !== "supported" || fresh.evidence_id !== receipt.evidence_id || fresh.value !== value) {
    throw new Error("Unverified correction")
  }
  return { ...fresh, verified: true as const }
}

const forgetReceipt = z.strictObject({
  status: z.literal("online_checked"),
  erased: z.int().nonnegative(),
  receipt_sha256: z.string().refine(validRevision).nullable(),
  audit_recorded: z.boolean(),
})

export type ForgetReceipt = z.infer<typeof forgetReceipt>

// All versions are in scope. Even a second identical request could remove a newer entry.
export async function forgetCustomerEvidence(
  scope: string, tenantId: string, customerId: string, attribute: keyof typeof attributes, signal: AbortSignal,
): Promise<ForgetReceipt> {
  if (process.env.NEXT_PUBLIC_MEMORUS_FORGET !== "true" ||
    !tenantId || tenantId !== tenantId.trim() || !customerId || customerId !== customerId.trim() ||
    typeof attribute !== "string" || !Object.prototype.hasOwnProperty.call(attributes, attribute)) {
    throw new Error("Invalid erasure scope")
  }
  signal.throwIfAborted()
  const data = await withMemoryChange(tenantId, () => apiFetch<unknown>("/ai/customer-memory/forget", {
    method: "POST",
    tenantId,
    headers: scopeHeaders(scope),
    body: JSON.stringify({
      customer_id: customerId, attribute, expected_shop_id: tenantId, confirm: "all_versions",
    }),
    cache: "no-store",
    redirect: "error",
    idempotencyKey: null,
    silent: true,
    signal,
  }))
  signal.throwIfAborted()
  return forgetReceipt.parse(data)
}

const handoff = z.union([
  z.strictObject({ status: z.literal("stale") }),
  z.strictObject({
    status: z.literal("supported"),
    value: proof.value.refine(validCorrectionValue),
    evidence_ids: z.tuple([proof.evidence_id]),
  }),
])

export function validRevision(value: string) {
  return value.length === 64 && /^[0-9a-f]{64}$/.test(value)
}

export async function verifyPaymentHandoff(
  scope: string, tenantId: string, customerId: string, revision: string | null, signal: AbortSignal,
): Promise<Supported | { status: "stale" }> {
  // Only an explicit null selects the single-use flow. Empty codes stay invalid.
  const claim = revision === null
  if (process.env.NEXT_PUBLIC_MEMORUS_HANDOFF !== "true" ||
    (claim ? process.env.NEXT_PUBLIC_MEMORUS_INBOX !== "true" : !validRevision(revision))) {
    throw new Error("Invalid handoff")
  }
  signal.throwIfAborted()
  const data = await apiFetch<unknown>(claim ? "/ai/customer-memory/claim" : "/ai/customer-memory/verify", {
    method: "POST",
    tenantId,
    headers: scopeHeaders(scope),
    body: JSON.stringify(claim ? { customer_id: customerId } : { customer_id: customerId, revision }),
    cache: "no-store",
    idempotencyKey: null,
    silent: true,
    signal,
  })
  signal.throwIfAborted()
  const fresh = handoff.parse(data)
  if (fresh.status === "stale") return fresh
  return { status: "supported", value: fresh.value, evidence_id: fresh.evidence_ids[0] }
}
