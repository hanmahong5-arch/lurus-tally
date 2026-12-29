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
    vi.useRealTimers()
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

  describe("owner erasure", () => {
    beforeEach(() => { vi.stubEnv("NEXT_PUBLIC_MEMORUS_FORGET", "true") })

    async function preview() {
      fetchMock.mockResolvedValueOnce(Response.json(supported))
      const view = render(panel)
      select()
      query()
      fireEvent.click(await screen.findByText("删除此属性的记忆"))
      expect(screen.queryByText(supported.value)).toBeNull()
      expect(screen.getByText("张三 · 送货地址")).toBeVisible()
      expect(screen.getByText("门店编号 shop1")).toBeVisible()
      expect(screen.getByText("客户编号 c1")).toBeVisible()
      expect(screen.getByText(/AI 对话会清空/)).toBeVisible()
      expect(screen.getByText("确认删除全部版本")).toBeDisabled()
      fireEvent.click(screen.getByRole("checkbox"))
      return view
    }

    it("is hidden without the explicit opt-in", async () => {
      vi.stubEnv("NEXT_PUBLIC_MEMORUS_FORGET", "false")
      fetchMock.mockResolvedValueOnce(Response.json(supported))
      render(panel)
      select()
      query()
      await screen.findByText(supported.value)
      expect(screen.queryByText("删除此属性的记忆")).toBeNull()
    })

    it.each(["cancel", "blur", "attribute", "customer", "owner"])("discards confirmation on %s", async (action) => {
      const view = await preview()
      if (action === "cancel") fireEvent.click(screen.getByText("取消删除"))
      if (action === "blur") fireEvent.blur(window)
      if (action === "attribute") select("contact")
      if (action === "customer") view.rerender(<CustomerMemoryPanel customer={{ ...customer, id: "other" }} />)
      if (action === "owner") {
        state.user.id = "second-owner"
        view.rerender(<CustomerMemoryPanel customer={customer} />)
      }
      expect(screen.queryByText("确认删除全部版本")).toBeNull()
      expect(fetchMock).toHaveBeenCalledTimes(1)
    })

    it("treats a timed out preview submission as unconfirmed without retry", async () => {
      await preview()
      vi.useFakeTimers()
      fetchMock.mockReturnValueOnce(new Promise(() => {}))
      fireEvent.click(screen.getByText("确认删除全部版本"))
      act(() => vi.advanceTimersByTime(10_000))
      expect(screen.getByText(/删除结果未核实/)).toBeVisible()
      expect(screen.getByText("重新查询")).toBeEnabled()
      expect(fetchMock.mock.calls.at(-1)![1].signal.aborted).toBe(true)
      expect(fetchMock).toHaveBeenCalledTimes(2)
    })

    it("shows verified erasure even if the final audit write failed", async () => {
      await preview()
      const digest = "a".repeat(64)
      fetchMock.mockResolvedValueOnce(Response.json({
        status: "online_checked", erased: 2, audit_recorded: false, receipt_sha256: digest,
      }))
      fireEvent.click(screen.getByText("确认删除全部版本"))
      expect(await screen.findByText("已删除 2 条在线记忆。")).toBeVisible()
      expect(screen.getByText(/审计记录未写入/)).toBeVisible()
      expect(screen.getByText(digest)).toBeVisible()
      expect(screen.queryByText("删除此属性的记忆")).toBeNull()
      expect(fetchMock).toHaveBeenCalledTimes(2)
      fireEvent.blur(window)
      expect(screen.queryByText(digest)).toBeNull()
    })

    it("requires review after a lost receipt and never automatically resubmits", async () => {
      await preview()
      fetchMock.mockRejectedValueOnce(new TypeError("offline"))
      fireEvent.click(screen.getByText("确认删除全部版本"))
      expect(await screen.findByText(/删除结果未核实/)).toBeVisible()
      expect(screen.queryByText("确认删除全部版本")).toBeNull()
      expect(fetchMock).toHaveBeenCalledTimes(2)
    })

    it("ignores late receipts after losing focus and blocks duplicate sends", async () => {
      await preview()
      let resolve!: (response: Response) => void
      fetchMock.mockReturnValueOnce(new Promise<Response>((done) => { resolve = done }))
      const button = screen.getByText("确认删除全部版本")
      fireEvent.click(button)
      fireEvent.click(button)
      expect(screen.getByLabelText("记忆属性")).toBeDisabled()
      fireEvent.blur(window)
      await act(async () => resolve(Response.json({
        status: "online_checked", erased: 1, audit_recorded: true, receipt_sha256: null,
      })))
      expect(screen.getByText(/删除结果未核实/)).toBeVisible()
      expect(screen.queryByText(/已删除 1 条/)).toBeNull()
      expect(fetchMock).toHaveBeenCalledTimes(2)
    })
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

  it("allows a new read after timeout and rejects a late proof even if fetch ignores abort", async () => {
    vi.useFakeTimers()
    let late!: (response: Response) => void
    fetchMock.mockReturnValueOnce(new Promise<Response>(resolve => { late = resolve }))
      .mockResolvedValueOnce(Response.json({ status: "incomplete" }))
    render(panel)
    select()
    query()
    act(() => vi.advanceTimersByTime(9_999))
    expect(screen.getByText("查询中…")).toBeDisabled()
    act(() => vi.advanceTimersByTime(1))
    expect(screen.getByText(/查询超时/)).toBeVisible()
    expect(fetchMock.mock.calls[0][1].signal.aborted).toBe(true)
    await act(async () => fireEvent.click(screen.getByText("重新查询")))
    await act(async () => late(Response.json(supported)))
    expect(screen.getByText(/记录不完整/)).toBeVisible()
    expect(screen.queryByText(supported.value)).toBeNull()
    expect(screen.queryByText(/暂无相关记录/)).toBeNull()
    expect(fetchMock).toHaveBeenCalledTimes(2)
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

  describe("owner correction", () => {
    const next = { ...supported, value: "送到东门📦", evidence_id: "8506e711-6279-4d97-b8be-a03baefc4c5e" }
    const applied = { status: "applied", evidence_id: next.evidence_id }
    beforeEach(() => vi.stubEnv("NEXT_PUBLIC_MEMORUS_CORRECT", "true"))

    function click(name: string) {
      fireEvent.click(screen.getByRole("button", { name }))
    }

    function enter(value: string) {
      fireEvent.change(screen.getByRole("textbox", { name: "新值" }), { target: { value } })
    }

    async function prepare() {
      fetchMock.mockResolvedValueOnce(Response.json(supported)).mockResolvedValueOnce(Response.json(matched))
      const view = render(panel)
      select()
      await act(async () => query())
      expect(screen.queryByText("更正记忆")).toBeNull()
      await act(async () => click("查看来源"))
      click("更正记忆")
      enter(next.value)
      click("核对更正")
      expect(fetchMock).toHaveBeenCalledTimes(2)
      return view
    }

    it("requires a second opt-in even on a matched source", async () => {
      vi.stubEnv("NEXT_PUBLIC_MEMORUS_CORRECT", "false")
      await openSource(Response.json(matched))
      await screen.findByRole("blockquote")
      expect(screen.queryByText("更正记忆")).toBeNull()
    })

    it("validates Unicode scalars, supports revision, and cancels without writing", async () => {
      await prepare()
      expect(screen.getByText("张三 · 送货地址")).toBeVisible()
      expect(screen.getByText(/原值.*送到前台/)).toBeVisible()
      expect(screen.getByText(/新值.*送到东门/)).toBeVisible()
      click("修改")
      expect(screen.getByDisplayValue(next.value)).toBeVisible()
      for (const value of ["", " ", " A", "A ", supported.value, "a\tb", "a\nb", "a\u009fb", "\ud800", "�", "📦".repeat(201)]) {
        enter(value)
        expect(screen.getByText("核对更正")).toBeDisabled()
      }
      enter("📦".repeat(200))
      click("核对更正")
      click("取消")
      expect(screen.queryByText("确认更正")).toBeNull()
      click("更正记忆")
      expect(screen.getByRole("textbox")).toHaveValue("")
      expect(fetchMock).toHaveBeenCalledTimes(2)
    })

    it("treats a timed out prepare submission as unconfirmed without retry", async () => {
      await prepare()
      vi.useFakeTimers()
      fetchMock.mockReturnValueOnce(new Promise(() => {}))
      expect(screen.getByText(/AI 对话会清空/)).toBeVisible()
      click("确认更正")
      act(() => vi.advanceTimersByTime(10_000))
      expect(screen.getByText(/更正结果未核实/)).toBeVisible()
      expect(screen.getByText("重新查询")).toBeEnabled()
      expect(fetchMock.mock.calls.at(-1)![1].signal.aborted).toBe(true)
      expect(fetchMock).toHaveBeenCalledTimes(3)
    })

    it("sends one conditional write only after confirmation then verifies the new proof", async () => {
      await prepare()
      fetchMock.mockResolvedValueOnce(Response.json(applied)).mockResolvedValueOnce(Response.json(next))
      click("确认更正")
      expect(screen.queryByText(supported.evidence_id)).toBeNull()
      expect(screen.queryByText("确认更正")).toBeNull()
      expect(screen.getByText("核实中…")).toBeDisabled()
      expect(await screen.findByText("已更正并核实。")).toBeVisible()
      expect(screen.getByText(next.value)).toBeVisible()
      expect(screen.getByText(next.evidence_id)).toBeVisible()
      expect(screen.queryByRole("blockquote")).toBeNull()
      expect(screen.queryByText("更正记忆")).toBeNull()
      expect(fetchMock).toHaveBeenCalledTimes(4)
      const [url, opts] = fetchMock.mock.calls[2]
      expect(url).toBe("/api/proxy/ai/customer-memory/correct")
      expect(opts.method).toBe("POST")
      expect(opts.cache).toBe("no-store")
      expect(opts.headers).not.toHaveProperty("Idempotency-Key")
      expect(JSON.parse(opts.body)).toEqual({
        expected_shop_id: "shop1", customer_id: "c1", attribute: "delivery_address",
        expected_evidence_id: supported.evidence_id, expected_value: supported.value,
        value: next.value, confirm: "correct_current",
      })
      expect(fetchMock.mock.calls[3][0]).toBe("/api/proxy/ai/customer-memory/evidence")
      expect(fetchMock.mock.calls[3][1].body).toEqual(fetchMock.mock.calls[0][1].body)
    })

    it.each([
      { body: { status: "changed" }, status: 200, note: /变更或失效/ },
      { body: { ...applied, evidence_id: supported.evidence_id }, status: 200, note: /更正结果未核实/ },
      { body: { ...applied, extra: true }, status: 200, note: /更正结果未核实/ },
      { body: { status: "changed", content: "private" }, status: 200, note: /更正结果未核实/ },
      { body: {}, status: 403, note: /店主权限/ },
      { body: {}, status: 503, note: /更正结果未核实/ },
    ])("drops old evidence on $status $body without retry", async ({ body, status, note }) => {
      await prepare()
      const log = vi.spyOn(console, "error").mockImplementation(() => {})
      try {
        fetchMock.mockResolvedValueOnce(Response.json(body, { status }))
        click("确认更正")
        expect(await screen.findByText(note)).toBeVisible()
        expect(screen.queryByText(supported.evidence_id)).toBeNull()
        expect(screen.queryByText(next.value)).toBeNull()
        expect(screen.queryByText("更正记忆")).toBeNull()
        expect(fetchMock.mock.calls.filter(([url]) => url.includes("customer-memory/"))).toHaveLength(3)
      } finally {
        log.mockRestore()
      }
    })

    it.each([{ ...next, value: "其他值" }, { ...next, evidence_id: supported.evidence_id }, { status: "missing" }])(
      "never reports success on mismatched readback %o", async (fresh) => {
        await prepare()
        fetchMock.mockResolvedValueOnce(Response.json(applied)).mockResolvedValueOnce(Response.json(fresh))
        click("确认更正")
        expect(await screen.findByText(/更正结果未核实/)).toBeVisible()
        expect(screen.queryByText("其他值")).toBeNull()
        expect(screen.queryByText(next.value)).toBeNull()
        expect(screen.queryByText(supported.evidence_id)).toBeNull()
        expect(fetchMock).toHaveBeenCalledTimes(4)
      },
    )

    it("recovers a lost response with a manual read, never an automatic write", async () => {
      await prepare()
      fetchMock.mockRejectedValueOnce(new TypeError("offline")).mockResolvedValueOnce(Response.json(next))
      click("确认更正")
      await screen.findByText(/更正结果未核实/)
      click("重新查询")
      expect(await screen.findByText(next.value)).toBeVisible()
      expect(fetchMock.mock.calls.filter(([url]) => url.endsWith("/correct"))).toHaveLength(1)
    })

    it.each(["draft", "pending", "readback", "blur", "customer", "attribute"])(
      "discards stale correction data after %s", async (action) => {
        vi.useFakeTimers()
        try {
          const { rerender } = await prepare()
          if (action === "readback") fetchMock.mockResolvedValueOnce(Response.json(applied))
          let resolve!: (response: Response) => void
          fetchMock.mockReturnValueOnce(new Promise((done) => { resolve = done }))
          if (action !== "draft") await act(async () => click("确认更正"))
          if (action === "customer") rerender(<CustomerMemoryPanel customer={{ ...customer, id: "c2" }} />)
          else if (action === "blur") fireEvent(window, new Event("blur"))
          else if (action === "attribute") select("contact")
          else act(() => vi.advanceTimersByTime(60_000))
          if (action !== "draft") expect(fetchMock.mock.calls[2][1].signal.aborted).toBe(true)
          await act(async () => resolve(Response.json(action === "readback" ? next : applied)))
          expect(fetchMock).toHaveBeenCalledTimes(action === "draft" ? 2 : action === "readback" ? 4 : 3)
          expect(screen.queryByText("确认更正")).toBeNull()
          expect(screen.queryByText("已更正并核实。")).toBeNull()
          expect(screen.queryByText(supported.evidence_id)).toBeNull()
          expect(screen.queryByText(next.evidence_id)).toBeNull()
        } finally {
          vi.useRealTimers()
        }
      },
    )
  })
})
