import { act, fireEvent, render, screen } from "@testing-library/react"
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"
import { withMemoryChange } from "@/lib/memory-version"
import { AIPage } from "@/app/(dashboard)/ai/ai-page"
import { AI_HISTORY_KEY, SIGNOUT_SIGNAL_KEY } from "@/lib/device-keys"
import { AIDrawer } from "./Drawer"

const session = vi.hoisted(() => ({
  status: "authenticated", data: { user: { id: "owner1", tenantId: "shop1", role: "owner" } },
}))
vi.mock("next-auth/react", () => ({ useSession: () => session }))
vi.mock("@/lib/telemetry", () => ({ trackEvent: vi.fn() }))

function mockChat(status?: unknown) {
  const requests: Array<{ history: unknown[] }> = []
  vi.stubGlobal("fetch", vi.fn(async (url: string, init: RequestInit) => {
    if (url.includes("/plans")) return Response.json({ items: [] })
    requests.push(JSON.parse(String(init.body)))
    const done = JSON.stringify({ finish_reason: "stop", recall_status: status, extra: "private detail" })
    return new Response(
      'event: chunk\ndata: {"content":"库存正常"}\n\n' +
      'event: done\ndata: ' + done + '\n\n',
      { headers: { "Content-Type": "text/event-stream" } },
    )
  }))
  return requests
}

describe("live memory recall notes", () => {
  beforeEach(() => {
    Element.prototype.scrollIntoView = vi.fn()
    session.data.user = { id: "owner1", tenantId: "shop1", role: "owner" }
    window.localStorage.clear()
  })

  afterEach(() => {
    vi.unstubAllGlobals()
    window.localStorage.clear()
  })

  it.each([
    ["used", "已向助手提供相关记忆。"],
    ["empty", "本次检索未找到可用的相关记忆。"],
    ["partial", "记忆检索不完整，请核对关键信息。"],
    ["unavailable", "暂时无法检索记忆，请稍后重试。"],
    ["timeout", "记忆检索超时，请稍后重试。"],
    ["disabled", "本轮未自动检索记忆。"],
  ])("shows only the approved text for %s on the full page", async (status, text) => {
    mockChat(status)
    render(<AIPage />)
    fireEvent.click(screen.getByText("哪些商品库存不足？"))
    expect(await screen.findByRole("status")).toHaveTextContent(text)
    expect(screen.queryByText(/private detail/)).toBeNull()
    expect(window.localStorage.getItem(AI_HISTORY_KEY)).not.toContain("recallStatus")
  })

  it.each([undefined, "private detail", { status: "used" }])("ignores old or unknown status %j", async (status) => {
    mockChat(status)
    render(<AIPage />)
    fireEvent.click(screen.getByText("哪些商品库存不足？"))
    await screen.findByText("库存正常")
    expect(screen.queryByRole("status")).toBeNull()
  })

  it("keeps drawer feedback out of follow-up prompts and cached history", async () => {
    const requests = mockChat("partial")
    render(<AIDrawer />)
    const ask = (query: string) => act(() => {
      window.dispatchEvent(new CustomEvent("tally:ai-query", { detail: { query } }))
    })
    ask("库存如何")
    expect(await screen.findByText(/记忆检索不完整/)).toHaveAttribute("role", "status")
    ask("还有呢")
    await screen.findByText("还有呢")
    await screen.findAllByText("库存正常")
    expect(requests[1].history).toEqual([
      { role: "user", content: "库存如何" },
      { role: "assistant", content: "库存正常" },
    ])
    expect(window.localStorage.getItem(AI_HISTORY_KEY)).not.toContain("recallStatus")
  })

  it.each([{ tenantId: "shop2" }, { id: "owner2" }, { role: "clerk" }, { role: "cashier" }])(
    "clears the live transcript and never prompts with prior scope after %o", async (change) => {
      const requests = mockChat("used")
      const { rerender } = render(<AIPage />)
      fireEvent.click(screen.getByText("哪些商品库存不足？"))
      await screen.findByText("库存正常")
      Object.assign(session.data.user, change)
      rerender(<AIPage />)
      expect(screen.queryByText("库存正常")).toBeNull()
      if ("role" in change && change.role === "cashier") {
        expect(screen.queryByRole("textbox")).toBeNull()
        return
      }
      fireEvent.click(screen.getByText("哪些商品库存不足？"))
      await screen.findByText("库存正常")
      expect(requests[1].history).toEqual([])
    },
  )

  it("ignores unscoped history and restores only after entitlement is confirmed", async () => {
    const messages = [{ role: "assistant", content: "旧对话", recallStatus: "used" }]
    window.localStorage.setItem(AI_HISTORY_KEY, JSON.stringify(messages))
    mockChat()
    const legacy = render(<AIPage />)
    await act(async () => {})
    expect(screen.queryByText("旧对话")).toBeNull()
    legacy.unmount()
    window.localStorage.setItem(AI_HISTORY_KEY, JSON.stringify({
      scope: JSON.stringify(["owner1", "shop1", "owner"]), messages,
    }))
    let resolve!: (response: Response) => void
    vi.stubGlobal("fetch", vi.fn(() => new Promise<Response>((done) => { resolve = done })))
    render(<AIPage />)
    expect(screen.queryByText("旧对话")).toBeNull()
    await act(async () => resolve(Response.json({ items: [] })))
    expect(screen.getByText("旧对话")).toBeVisible()
    expect(screen.queryByRole("status")).toBeNull()
    fireEvent(window, new StorageEvent("storage", { key: SIGNOUT_SIGNAL_KEY, newValue: "1" }))
    expect(screen.queryByText("旧对话")).toBeNull()
  })

  it.each(["drawer", "page"])("aborts %s and ignores late data after shop switch", async (surface) => {
    let resolve!: (response: Response) => void
    let signal!: AbortSignal
    vi.stubGlobal("fetch", vi.fn(async (url: string, init: RequestInit) => {
      if (url.includes("/plans")) return Response.json({ items: [] })
      signal = init.signal!
      return new Promise<Response>((done) => { resolve = done })
    }))
    const Chat = surface === "page" ? AIPage : AIDrawer
    const { rerender } = render(<Chat />)
    if (surface === "page") fireEvent.click(screen.getByText("哪些商品库存不足？"))
    else fireEvent(window, new CustomEvent("tally:ai-query", { detail: { query: "旧请求" } }))
    await vi.waitFor(() => expect(signal).toBeDefined())
    session.data.user.tenantId = "shop2"
    rerender(<Chat />)
    expect(signal.aborted).toBe(true)
    await act(async () => resolve(new Response(
      'event: chunk\ndata: {"content":"已过期"}\n\nevent: done\ndata: {"recall_status":"used"}\n\n',
    )))
    expect(screen.queryByText("已过期")).toBeNull()
    expect(window.localStorage.getItem(AI_HISTORY_KEY)).toBeNull()
  })

  it("does not reuse a pre-change answer even when an older tab restores its raw cache", async () => {
    const requests = mockChat("used")
    const first = render(<AIPage />)
    fireEvent.click(screen.getByText("哪些商品库存不足？"))
    await screen.findByText("库存正常")
    const stale = window.localStorage.getItem(AI_HISTORY_KEY)!
    expect(stale).toContain("库存正常")
    await act(async () => { await withMemoryChange("other-shop", async () => {}) })
    expect(screen.getByText("库存正常")).toBeVisible()
    expect(window.localStorage.getItem(AI_HISTORY_KEY)).toBe(stale)
    await act(async () => {
      await expect(withMemoryChange("shop1", async () => { throw Error("reply lost") })).rejects.toThrow()
    })
    expect(window.localStorage.getItem(AI_HISTORY_KEY)).toBeNull()
    expect(screen.queryByText("库存正常")).toBeNull()
    first.unmount()
    window.localStorage.setItem(AI_HISTORY_KEY, stale)
    render(<AIPage />)
    await act(async () => {})
    expect(screen.queryByText("库存正常")).toBeNull()
    fireEvent.click(screen.getByText("哪些商品库存不足？"))
    await screen.findByText("库存正常")
    expect(requests[1].history).toEqual([])
  })

  it.each(["drawer", "page"])("aborts a pending %s answer on remote memory replacement", async surface => {
    let signal!: AbortSignal
    let late!: (response: Response) => void
    vi.stubGlobal("fetch", vi.fn(async (url: string, init: RequestInit) => {
      expect(new Headers(init.headers).get("X-Tally-Expected-Scope")).toBe(
        encodeURIComponent(JSON.stringify(["owner1", "shop1", "owner"])),
      )
      if (url.includes("/plans")) return Response.json({ items: [] })
      signal = init.signal!
      return new Promise<Response>(resolve => { late = resolve })
    }))
    if (surface === "page") {
      render(<AIPage />)
      fireEvent.click(screen.getByText("哪些商品库存不足？"))
    } else {
      render(<AIDrawer />)
      fireEvent(window, new CustomEvent("tally:ai-query", { detail: { query: "旧请求" } }))
    }
    await vi.waitFor(() => expect(signal).toBeDefined())
    const key = "tally:memory-version:shop1"
    window.localStorage.setItem(key, "another-version")
    fireEvent(window, new StorageEvent("storage", { key, newValue: "another-version" }))
    expect(signal.aborted).toBe(true)
    await act(async () => late(new Response('event: chunk\ndata: {"content":"已过期"}\n\nevent: done\ndata: {}\n\n')))
    expect(screen.queryByText("已过期")).toBeNull()
    expect(window.localStorage.getItem(AI_HISTORY_KEY)).toBeNull()
  })

  it("removes live and cached history on both surfaces after denial", async () => {
    mockChat("used")
    const first = render(<AIPage />)
    fireEvent.click(screen.getByText("哪些商品库存不足？"))
    await screen.findByText("库存正常")
    first.unmount()
    render(<><AIPage /><AIDrawer /></>)
    await screen.findAllByText("库存正常")
    vi.stubGlobal("fetch", vi.fn(async () => Response.json({ error: "private detail" }, { status: 403 })))
    fireEvent(window, new CustomEvent("tally:ai-query", { detail: { query: "另一个请求" } }))
    await vi.waitFor(() => expect(screen.getAllByText(/核对登录状态和门店权限/)).toHaveLength(2))
    expect(screen.queryByText("库存正常")).toBeNull()
    expect(screen.queryByText(/private detail/)).toBeNull()
    expect(window.localStorage.getItem(AI_HISTORY_KEY)).toBeNull()
  })
})
