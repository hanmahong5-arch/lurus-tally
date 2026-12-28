import { act, fireEvent, render, screen } from "@testing-library/react"
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"
import { CustomerMemoryPanel } from "./CustomerMemoryPanel"

const state = vi.hoisted(() => ({
  user: { id: "owner1", tenantId: "shop1", role: "owner" },
  status: "authenticated",
}))
vi.mock("next-auth/react", () => ({
  useSession: () => ({ data: { user: state.user }, status: state.status }),
}))

const customer = { id: "c1", tenant_id: "shop1", name: "张三", created_at: "", updated_at: "" }
const supported = { status: "supported", value: "送到前台", evidence_id: "8506e711-6279-4d97-b8be-a03baefc4c5d" }
const fetchMock = vi.fn()
const panel = <CustomerMemoryPanel customer={customer} />

function select(value = "delivery_address") {
  fireEvent.change(screen.getByLabelText("记忆属性"), { target: { value } })
}

function query() {
  fireEvent.click(screen.getByRole("button", { name: "查询" }))
}

describe("CustomerMemoryPanel", () => {
  beforeEach(() => {
    vi.stubEnv("NEXT_PUBLIC_MEMORUS_REVIEW", "true")
    vi.stubGlobal("fetch", fetchMock.mockReset())
    state.user = { id: "owner1", tenantId: "shop1", role: "owner" }
    state.status = "authenticated"
  })
  afterEach(() => {
    vi.unstubAllEnvs()
    vi.unstubAllGlobals()
  })

  it.each([
    { role: "manager" }, { role: "" }, { tenantId: "" }, { tenantId: "shop2" }, { id: "" },
  ])("does not display for %o", (fields) => {
    Object.assign(state.user, fields)
    render(panel)
    expect(screen.queryByLabelText("客户记忆")).toBeNull()
    expect(fetchMock).not.toHaveBeenCalled()
  })

  it("requires opt-in and an authenticated session", () => {
    vi.stubEnv("NEXT_PUBLIC_MEMORUS_REVIEW", "false")
    const { rerender } = render(panel)
    expect(screen.queryByLabelText("客户记忆")).toBeNull()
    vi.stubEnv("NEXT_PUBLIC_MEMORUS_REVIEW", "true")
    state.status = "loading"
    rerender(<CustomerMemoryPanel customer={customer} />)
    expect(screen.queryByLabelText("客户记忆")).toBeNull()
  })

  it("queries one single-value slot explicitly and clears the value during refresh", async () => {
    fetchMock.mockResolvedValueOnce(Response.json(supported)).mockResolvedValueOnce(Response.json({ status: "conflict" }))
    render(panel)
    expect(screen.getByRole("button")).toBeDisabled()
    expect(screen.getAllByRole("option").map((o) => o.getAttribute("value"))).toEqual([
      "", "payment_method", "settlement", "delivery_address", "delivery_time", "delivery_method",
      "packaging", "contact", "invoice", "price_terms",
    ])
    select()
    expect(fetchMock).not.toHaveBeenCalled()
    query()
    expect(fetchMock).toHaveBeenCalledWith("/api/proxy/ai/customer-memory/evidence", expect.objectContaining({
      method: "POST", cache: "no-store",
      body: JSON.stringify({ customer_id: "c1", attribute: "delivery_address", expected_shop_id: "shop1" }),
    }))
    expect(fetchMock.mock.calls[0][1].headers).not.toHaveProperty("Idempotency-Key")
    expect(await screen.findByText(supported.value)).toBeInTheDocument()
    expect(screen.getByText(supported.evidence_id)).toBeInTheDocument()
    fireEvent.click(screen.getByText("重新查询"))
    expect(screen.queryByText(supported.value)).toBeNull()
    expect(await screen.findByText(/记录相互冲突/)).toBeInTheDocument()
  })

  it("expires a visible snapshot without another request", async () => {
    vi.useFakeTimers()
    try {
      fetchMock.mockResolvedValueOnce(Response.json(supported))
      render(panel)
      select()
      await act(async () => query())
      expect(screen.getByText(supported.evidence_id)).toBeVisible()
      act(() => vi.advanceTimersByTime(60_000))
      expect(screen.queryByText(supported.evidence_id)).toBeNull()
      expect(screen.queryByText(supported.value)).toBeNull()
      expect(fetchMock).toHaveBeenCalledTimes(1)
    } finally {
      vi.useRealTimers()
    }
  })

  it.each(["attribute", "blur", "hidden", "customer", "tenant", "account", "role"])(
    "rejects delayed responses after %s changes even if transport ignores cancellation", async (change) => {
      let respond!: (response: Response) => void
      fetchMock.mockReturnValueOnce(new Promise<Response>((resolve) => { respond = resolve }))
      const { rerender } = render(panel)
      select()
      query()
      if (change === "attribute") select("contact")
      if (change === "blur") fireEvent(window, new Event("blur"))
      if (change === "hidden") {
        const hidden = vi.spyOn(document, "hidden", "get").mockReturnValue(true)
        fireEvent(document, new Event("visibilitychange"))
        hidden.mockRestore()
      }
      if (change === "customer") rerender(<CustomerMemoryPanel customer={{ ...customer, id: "c2" }} />)
      if (change === "tenant" || change === "account" || change === "role") {
        if (change === "tenant") state.user.tenantId = "shop2"
        if (change === "account") state.user.id = "owner2"
        if (change === "role") state.user.role = "clerk"
        rerender(<CustomerMemoryPanel customer={{ ...customer, tenant_id: state.user.tenantId }} />)
      }
      expect(fetchMock.mock.calls[0][1].signal.aborted).toBe(true)
      await act(async () => { respond(Response.json(supported)) })
      expect(screen.queryByText(supported.value)).toBeNull()
      expect(fetchMock).toHaveBeenCalledTimes(1)
    },
  )

  it.each([
    { ...supported, extra: true }, { ...supported, evidence_id: "invalid" },
    { ...supported, value: " " }, { ...supported, status: "missing" }, { status: "unknown" },
  ])("discards malformed payload %o", async (body) => {
    fetchMock.mockResolvedValueOnce(Response.json(body))
    render(panel)
    select()
    query()
    expect(await screen.findByText(/暂时无法核实/)).toBeInTheDocument()
    expect(screen.queryByText(supported.value)).toBeNull()
  })

  it.each([401, 403, 404])("clears prior evidence on HTTP %i without rendering error details", async (status) => {
    fetchMock.mockResolvedValueOnce(Response.json(supported))
      .mockResolvedValueOnce(Response.json({ detail: "内部错误详情" }, { status }))
    render(panel)
    select()
    query()
    await screen.findByText(supported.value)
    fireEvent.click(screen.getByText("重新查询"))
    await screen.findByText(status === 404 ? /暂时无法核实/ : /店主权限/)
    expect(screen.queryByText(supported.value)).toBeNull()
    expect(screen.queryByText("内部错误详情")).toBeNull()
  })

  const matched = {
    ...supported, status: "matched", content: "📦 送到前台，谢谢", effective_from: "2026-01-30T03:30:00.123456789Z",
  }

  async function openSource(response: Response | Promise<Response>, value = supported.value) {
    fetchMock.mockResolvedValueOnce(Response.json({ ...supported, value })).mockReturnValueOnce(response)
    const view = render(panel)
    select()
    await act(async () => query())
    expect(fetchMock).toHaveBeenCalledTimes(1)
    fireEvent.click(screen.getByRole("button", { name: "查看来源" }))
    expect(screen.queryByText(supported.evidence_id)).toBeNull()
    return view
  }

  it("requests only the expected proof, highlights a unique value and preserves the original expiry", async () => {
    vi.useFakeTimers()
    try {
      fetchMock.mockResolvedValueOnce(Response.json(supported)).mockResolvedValueOnce(Response.json(matched))
      render(panel)
      select()
      await act(async () => query())
      act(() => vi.advanceTimersByTime(50_000))
      await act(async () => { fireEvent.click(screen.getByText("查看来源")) })
      expect(fetchMock).toHaveBeenLastCalledWith("/api/proxy/ai/customer-memory/source", expect.objectContaining({
        method: "POST", cache: "no-store",
        body: JSON.stringify({
          customer_id: "c1", attribute: "delivery_address", expected_shop_id: "shop1",
          expected_evidence_id: supported.evidence_id,
        }),
      }))
      expect(fetchMock.mock.calls[1][1].headers).not.toHaveProperty("Idempotency-Key")
      expect(screen.getByRole("blockquote")).toHaveTextContent(matched.content)
      expect(screen.getByRole("mark")).toHaveTextContent(supported.value)
      expect(screen.getByRole("time")).toHaveAttribute("datetime", matched.effective_from)
      expect(screen.getByRole("time")).toHaveTextContent("11:30:00")
      act(() => vi.advanceTimersByTime(10_000))
      expect(screen.queryByRole("blockquote")).toBeNull()
      expect(screen.queryByText(supported.evidence_id)).toBeNull()
    } finally {
      vi.useRealTimers()
    }
  })

  it.each(["20 或 20 元", "120元", "20.5元", "<b>二十元</b>"])("renders %s without misleading highlights", async (content) => {
    await openSource(Response.json({ ...matched, content, value: "20" }), "20")
    expect(await screen.findByRole("blockquote")).toHaveTextContent(content)
    expect(screen.queryByRole("mark")).toBeNull()
  })

  it.each([
    { status: "changed" },
    { ...matched, value: "送到前台 " },
    { ...matched, evidence_id: "8506e711-6279-4d97-b8be-a03baefc4c5e" },
  ])("discards both snapshots on changed proof %o", async (payload) => {
    await openSource(Response.json(payload))
    expect(await screen.findByText(/变更或失效/)).toBeVisible()
    expect(screen.queryByText(supported.evidence_id)).toBeNull()
    expect(screen.queryByText(supported.value)).toBeNull()
    expect(screen.queryByRole("blockquote")).toBeNull()
  })

  it.each([
    { status: "changed", content: "sensitive" }, { ...matched, extra: true },
    { ...matched, effective_from: "2026-01-30T03:30:00" }, { ...matched, effective_from: "2026-01-30T03:30Z" },
    { ...matched, content: " " }, supported,
  ])("rejects malformed source %o", async (payload) => {
    await openSource(Response.json(payload))
    expect(await screen.findByText(/暂时无法核实/)).toBeVisible()
    expect(screen.queryByRole("blockquote")).toBeNull()
    expect(screen.queryByText(supported.evidence_id)).toBeNull()
  })

  it("drops the proof and raw response on source access revocation", async () => {
    await openSource(Response.json(matched, { status: 403 }))
    expect(await screen.findByText(/店主权限/)).toBeVisible()
    expect(screen.queryByRole("blockquote")).toBeNull()
    expect(screen.queryByText(supported.evidence_id)).toBeNull()
  })

  it.each(["blur", "attribute", "customer", "expiry"])("rejects late source after %s", async (action) => {
    vi.useFakeTimers()
    try {
      let resolve!: (response: Response) => void
      const { rerender } = await openSource(new Promise<Response>((done) => { resolve = done }))
      if (action === "customer") rerender(<CustomerMemoryPanel customer={{ ...customer, id: "c2" }} />)
      if (action === "expiry") act(() => vi.advanceTimersByTime(60_000))
      if (action === "blur") fireEvent(window, new Event("blur"))
      if (action === "attribute") select("contact")
      expect(fetchMock.mock.calls[1][1].signal.aborted).toBe(true)
      await act(async () => resolve(Response.json(matched)))
      expect(screen.queryByRole("blockquote")).toBeNull()
      expect(screen.queryByText(supported.evidence_id)).toBeNull()
    } finally {
      vi.useRealTimers()
    }
  })
})
