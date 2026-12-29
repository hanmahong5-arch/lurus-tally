import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"
import { forgetCustomerEvidence } from "./customer-memory"

const tenant = "52e16c98-6866-4045-b766-059afe39d333"
const scope = JSON.stringify(["owner", tenant, "owner"])
const customer = "ba0f629d-d43f-44dd-90b3-0e7e99113e9b"
const receipt = {
  status: "online_checked", erased: 2, receipt_sha256: "a1".repeat(32), audit_recorded: true,
}
const send = vi.fn()
const forget = (signal = new AbortController().signal) =>
  forgetCustomerEvidence(scope, tenant, customer, "payment_method", signal)

describe("forgetCustomerEvidence", () => {
  beforeEach(() => {
    vi.stubEnv("NEXT_PUBLIC_MEMORUS_FORGET", "true")
    vi.stubGlobal("fetch", send.mockReset())
  })
  afterEach(() => {
    vi.unstubAllGlobals()
    vi.unstubAllEnvs()
  })

  it("sends only the confirmed shop, customer and slot once", async () => {
    const signal = new AbortController().signal
    send.mockResolvedValueOnce(Response.json(receipt))
    await expect(forget(signal)).resolves.toEqual(receipt)
    expect(send).toHaveBeenCalledTimes(1)
    const [url, init] = send.mock.calls[0]
    expect(url).toBe("/api/proxy/ai/customer-memory/forget")
    expect(init).toMatchObject({ method: "POST", cache: "no-store", redirect: "error" })
    expect(init.signal).toBe(signal)
    expect(init.headers).toEqual({ "Content-Type": "application/json", "X-Tenant-ID": tenant, "X-Tally-Expected-Scope": encodeURIComponent(scope) })
    expect(JSON.parse(init.body)).toEqual({
      expected_shop_id: tenant, customer_id: customer, attribute: "payment_method", confirm: "all_versions",
    })
  })

  it.each([0, 1])("keeps a missing digest and audit warning for %i erased", async (erased) => {
    const outcome = { ...receipt, erased, receipt_sha256: null, audit_recorded: false }
    send.mockResolvedValueOnce(Response.json(outcome))
    await expect(forget()).resolves.toEqual(outcome)
    expect(send).toHaveBeenCalledTimes(1)
  })

  it("requires opt-in, a named scope, a supported slot and a live confirmation", async () => {
    const controller = new AbortController()
    const signal = controller.signal
    vi.stubEnv("NEXT_PUBLIC_MEMORUS_FORGET", "false")
    await expect(forget()).rejects.toThrow()
    vi.stubEnv("NEXT_PUBLIC_MEMORUS_FORGET", "true")
    await expect(forgetCustomerEvidence(scope, " ", customer, "payment_method", signal)).rejects.toThrow()
    await expect(forgetCustomerEvidence(scope, tenant, "", "payment_method", signal)).rejects.toThrow()
    await expect(forgetCustomerEvidence(scope, tenant, customer, "constructor" as never, signal)).rejects.toThrow()
    controller.abort()
    await expect(forget(signal)).rejects.toThrow()
    expect(send).not.toHaveBeenCalled()
  })

  it("disregards a late receipt after the user leaves the scope", async () => {
    const controller = new AbortController()
    send.mockResolvedValueOnce(Response.json(receipt))
    const result = forget(controller.signal)
    controller.abort()
    await expect(result).rejects.toThrow()
    expect(send).toHaveBeenCalledTimes(1)
  })

  it.each([
    { status: "unconfirmed" }, { erased: -1 }, { erased: 1.5 }, { erased: 2 ** 53 },
    { erased: "2" }, { erased: null }, { receipt_sha256: "F".repeat(64) },
    { receipt_sha256: "wrong" }, { receipt_sha256: undefined }, { audit_recorded: 1 },
    { audit_recorded: undefined }, { value: "unexpected" },
  ])("rejects malformed or overbroad receipts %o", async (patch) => {
    send.mockResolvedValueOnce(Response.json({ ...receipt, ...patch }))
    await expect(forget()).rejects.toThrow()
    expect(send).toHaveBeenCalledTimes(1)
  })

  it("does not accept a receipt when the authenticated shop changed", async () => {
    send.mockResolvedValueOnce(Response.json(receipt, { status: 409 }))
    await expect(forget()).rejects.toMatchObject({ status: 409 })
    expect(send).toHaveBeenCalledTimes(1)
  })

  it("never retries an unconfirmed erasure", async () => {
    send.mockRejectedValueOnce(new TypeError("connection lost"))
    await expect(forget()).rejects.toThrow()
    expect(send).toHaveBeenCalledTimes(1)
  })
})
