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

const evidence = z.union([
  z.strictObject({
    status: z.literal("supported"),
    value: z.string().trim().min(1),
    evidence_id: z.uuid().refine((id) => id !== "00000000-0000-0000-0000-000000000000"),
  }),
  z.strictObject({
    status: z.enum(["missing", "ended", "not_yet", "conflict", "multiple", "incomplete", "unstructured"]),
  }),
])

export type Evidence = z.infer<typeof evidence>

export async function getCustomerEvidence(
  tenantId: string, customerId: string, attribute: keyof typeof attributes, signal: AbortSignal,
): Promise<Evidence> {
  return evidence.parse(await apiFetch<unknown>("/ai/customer-memory/evidence", {
    method: "POST",
    tenantId,
    body: JSON.stringify({ customer_id: customerId, attribute, expected_shop_id: tenantId }),
    cache: "no-store",
    idempotencyKey: null,
    silent: true,
    signal,
  }))
}
