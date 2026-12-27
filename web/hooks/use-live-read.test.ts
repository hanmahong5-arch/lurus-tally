import { act, renderHook, cleanup } from "@testing-library/react"
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"
import { useLiveRead } from "./use-live-read"
import { importProducts } from "@/lib/api/products"
import { uploadPartnerCsv } from "@/lib/api/partner-import"
import { apiFetch } from "@/lib/api/client"

const advance = (ms: number) => act(async () => { await vi.advanceTimersByTimeAsync(ms) })
let visible = true
let online = true
let channel: Channel

class Channel {
  constructor() { channel = this }
  postMessage = vi.fn()
  close = vi.fn()
  onmessage?: () => void
}

beforeEach(() => {
  vi.useFakeTimers()
  visible = online = true
  vi.spyOn(document, "visibilityState", "get").mockImplementation(() => visible ? "visible" : "hidden")
  vi.spyOn(navigator, "onLine", "get").mockImplementation(() => online)
  vi.stubGlobal("BroadcastChannel", Channel)
})

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
  vi.useRealTimers()
})

describe("useLiveRead", () => {
  it("pauses when hidden or offline and combines foreground and reconnect events", async () => {
    const read = vi.fn()
    const { unmount } = renderHook(() => useLiveRead(read, []))
    expect(read.mock.calls[0][2]).toBe(false)
    await advance(45_000)
    expect(read.mock.calls[1][2]).toBe(true)
    visible = false
    document.dispatchEvent(new Event("visibilitychange"))
    await advance(180_000)
    visible = true
    online = false
    document.dispatchEvent(new Event("visibilitychange"))
    await advance(60_000)
    expect(read).toHaveBeenCalledTimes(2)
    online = true
    window.dispatchEvent(new Event("online"))
    window.dispatchEvent(new Event("focus"))
    window.dispatchEvent(new PageTransitionEvent("pageshow", { persisted: true }))
    await advance(250)
    expect(read).toHaveBeenCalledTimes(3)
    unmount()
    expect(channel.close).toHaveBeenCalledOnce()
    window.dispatchEvent(new Event("focus"))
    await advance(60_000)
    expect(read).toHaveBeenCalledTimes(3)
  })

  it("coalesces invalidations while busy and cancels the old tenant on switch", async () => {
    let resolve!: () => void
    const read = vi.fn((_signal: AbortSignal, _cancelled: () => boolean) => new Promise<void>((done) => { resolve = done }))
    const { rerender } = renderHook((tenant) => useLiveRead(read, [tenant]), { initialProps: "A" })
    const first = resolve
    channel.onmessage?.()
    rerender("B")
    const [signal, cancelled] = read.mock.calls[0]
    expect(signal.aborted && cancelled()).toBe(true)
    first()
    await advance(60_000)
    expect(read).toHaveBeenCalledTimes(2)
    channel.onmessage?.()
    channel.onmessage?.()
    window.dispatchEvent(new Event("focus"))
    await advance(60_000)
    expect(read).toHaveBeenCalledTimes(2)
    resolve()
    await advance(250)
    expect(read).toHaveBeenCalledTimes(3)
  })

  it("notifies only when a CSV import commits new rows", async () => {
    renderHook(() => useLiveRead(vi.fn(), []))
    const csv = new File(["name\nAlpha"], "rows.csv", { type: "text/csv" })
    vi.stubGlobal("fetch", vi.fn()
      .mockResolvedValueOnce(Response.json({ imported: 1 }))
      .mockResolvedValueOnce(Response.json({ created: 0 }))
      .mockResolvedValueOnce(Response.json({ imported: 1 }))
      .mockResolvedValueOnce(Response.json({ created: 1 })))
    await importProducts(csv, { dryRun: true })
    await uploadPartnerCsv("customers", csv)
    expect(channel.postMessage).not.toHaveBeenCalled()
    await importProducts(csv, { dryRun: false })
    await uploadPartnerCsv("suppliers", csv)
    expect(channel.postMessage.mock.calls).toEqual([[null], [null]])
  })

  it("sends only a data-free signal for a committed business write", async () => {
    const read = vi.fn()
    renderHook(() => useLiveRead(read, []))
    const request = vi.fn().mockResolvedValueOnce(new Response("{}"))
      .mockResolvedValueOnce(new Response("{}", { status: 409 }))
      .mockResolvedValueOnce(new Response(null, { status: 204 }))
    vi.stubGlobal("fetch", request)
    await apiFetch("/sale-bills")
    await expect(apiFetch("/sale-bills/1", { method: "PATCH", silent: true })).rejects.toThrow()
    expect(channel.postMessage).not.toHaveBeenCalled()
    await apiFetch("/sale-bills/quick-checkout", { method: "POST", body: "{}" })
    for (const resource of ["customers", "suppliers"]) {
      request.mockResolvedValueOnce(new Response(null, { status: 204 }))
      await apiFetch(`/${resource}/1`, { method: "PATCH", body: "{}" })
    }
    expect(channel.postMessage.mock.calls).toEqual([[null], [null], [null]])
    await advance(500)
    expect(read).toHaveBeenCalledOnce()
    channel.onmessage?.()
    await advance(250)
    expect(read).toHaveBeenCalledTimes(2)
  })
})
