import { act, fireEvent, render, screen } from "@testing-library/react"
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"
import { CustomerMemoryPanel } from "./CustomerMemoryPanel"

const session = vi.hoisted(() => ({
  user: { id: "owner1", tenantId: "shop1", role: "owner" },
  status: "authenticated",
}))
vi.mock("next-auth/react", () => ({
  useSession: () => ({ data: { user: session.user }, status: session.status }),
}))

const customer = {
  id: "1381c53c-508d-42c0-bbce-23c50e6ee1aa", tenant_id: "shop1", name: "张三", created_at: "", updated_at: "",
}
const revision = "0123456789abcdef".repeat(4)
const receipt = "8506e711-6279-4d97-b8be-a03baefc4c5d"
const supported = { status: "supported", value: "银行转账", evidence_ids: [receipt] }
const fetchMock = vi.fn()
const input = () => screen.getByLabelText("交接码")
const verify = () => screen.getByRole("button", { name: "核验付款方式" })

function openHandoff() {
  const view = render(<CustomerMemoryPanel customer={customer} />)
  fireEvent.click(screen.getByRole("button", { name: "核验交接" }))
  return view
}

function enter(code: string) {
  fireEvent.change(input(), { target: { value: code } })
}

function submit() {
  enter(revision)
  fireEvent.click(verify())
}

function expectNoProof() {
  expect(screen.queryByText(supported.value)).toBeNull()
  expect(screen.queryByText(receipt)).toBeNull()
}

describe("CustomerMemoryPanel payment handoff", () => {
  beforeEach(() => {
    vi.stubEnv("NEXT_PUBLIC_MEMORUS_REVIEW", "true")
    vi.stubEnv("NEXT_PUBLIC_MEMORUS_HANDOFF", "true")
    vi.stubGlobal("fetch", fetchMock.mockReset())
    session.user = { id: "owner1", tenantId: "shop1", role: "owner" }
    session.status = "authenticated"
  })

  afterEach(() => {
    vi.useRealTimers()
    vi.restoreAllMocks()
    vi.unstubAllEnvs()
    vi.unstubAllGlobals()
  })

  it.each([true, false])("bounds handoff waiting without repeating a claim (%s)", async (claim) => {
    vi.useFakeTimers()
    vi.stubEnv("NEXT_PUBLIC_MEMORUS_INBOX", "true")
    let late!: (response: Response) => void
    fetchMock.mockReturnValueOnce(new Promise<Response>(resolve => { late = resolve }))
    openHandoff()
    if (claim) fireEvent.click(screen.getByRole("button", { name: /领取并核验/ }))
    else submit()
    act(() => vi.advanceTimersByTime(10_000))
    await act(async () => late(Response.json(supported)))
    expect(screen.getByText(claim ? /未能确认领取结果/ : /核验超时/)).toBeVisible()
    expect(fetchMock.mock.calls[0][1].signal.aborted).toBe(true)
    expect(fetchMock).toHaveBeenCalledTimes(1)
    expectNoProof()
  })

  it("never claims on open or while a manual code is present", () => {
    vi.stubEnv("NEXT_PUBLIC_MEMORUS_INBOX", "true")
    openHandoff()
    enter(revision)
    expect(screen.getByRole("button", { name: /领取并核验/ })).toBeDisabled()
    expect(fetchMock).not.toHaveBeenCalled()
  })

  it("claims only once on response loss and clears previous proof", async () => {
    vi.stubEnv("NEXT_PUBLIC_MEMORUS_INBOX", "true")
    fetchMock.mockResolvedValueOnce(Response.json(supported)).mockRejectedValueOnce(new Error("offline"))
    openHandoff()
    const claim = screen.getByRole("button", { name: /领取并核验/ })
    fireEvent.click(claim)
    await screen.findByText(receipt)
    expect(fetchMock.mock.calls[0][0]).toBe("/api/proxy/ai/customer-memory/claim")
    expect(JSON.parse(fetchMock.mock.calls[0][1].body)).toEqual({ customer_id: customer.id })
    fireEvent.click(claim)
    await screen.findByText(/未能确认领取结果/)
    expectNoProof()
    expect(fetchMock).toHaveBeenCalledTimes(2)
  })

  it.each(["review off", "handoff off", "loading", "manager", "other shop", "missing user"])(
    "does not offer verification for %s", (condition) => {
      if (condition === "review off") vi.stubEnv("NEXT_PUBLIC_MEMORUS_REVIEW", "false")
      if (condition === "handoff off") vi.stubEnv("NEXT_PUBLIC_MEMORUS_HANDOFF", undefined)
      if (condition === "loading") session.status = "loading"
      if (condition === "manager") session.user.role = "manager"
      if (condition === "other shop") session.user.tenantId = "shop2"
      if (condition === "missing user") session.user.id = ""
      render(<CustomerMemoryPanel customer={customer} />)
      expect(screen.queryByRole("button", { name: "核验交接" })).toBeNull()
      expect(screen.queryByLabelText("交接码")).toBeNull()
      expect(fetchMock).not.toHaveBeenCalled()
    },
  )

  it("accepts only a complete lowercase hex code and sends it once in a private POST", async () => {
    fetchMock.mockResolvedValueOnce(Response.json(supported))
    openHandoff()
    expect(input()).toHaveAttribute("type", "password")
    for (const code of ["", revision.slice(1), revision + "0", revision.toUpperCase(), "g".repeat(64)]) {
      enter(code)
      expect(verify()).toBeDisabled()
    }
    enter(revision)
    expect(fetchMock).not.toHaveBeenCalled()
    const button = verify()
    fireEvent.click(button)
    expect(input()).toHaveValue("")
    expect(button).toBeDisabled()
    expect(fetchMock).toHaveBeenCalledTimes(1)
    const [url, options] = fetchMock.mock.calls[0]
    expect(url).toBe("/api/proxy/ai/customer-memory/verify")
    expect(options).toMatchObject({ method: "POST", cache: "no-store" })
    expect(JSON.parse(options.body)).toEqual({ customer_id: customer.id, revision })
    expect(options.headers).not.toHaveProperty("Idempotency-Key")
    expect(await screen.findByText(supported.value)).toBeVisible()
    expect(screen.getByText(receipt)).toBeVisible()
    expect(document.body).not.toHaveTextContent(revision)
    enter("a")
    expectNoProof()
  })

  it.each([
    { ...supported, revision }, { ...supported, evidence_ids: [] }, { ...supported, evidence_ids: [receipt, receipt] },
    { ...supported, evidence_ids: ["invalid"] }, { ...supported, evidence_ids: ["00000000-0000-0000-0000-000000000000"] },
    { ...supported, value: " " }, { ...supported, status: "stale" }, { status: "unknown" },
    { status: "supported", value: supported.value, evidence_id: receipt },
  ])("rejects malformed or unexpected proof %o", async (body) => {
    fetchMock.mockResolvedValueOnce(Response.json(body))
    openHandoff()
    submit()
    expect(await screen.findByText(/核验失败/)).toBeVisible()
    expectNoProof()
    expect(screen.queryByText(/交接已失效/)).toBeNull()
    expect(document.body).not.toHaveTextContent(revision)
  })

  it.each(["stale", "network", 401, 403, 503])("clears proof and hides private details on %s", async (failure) => {
    const log = vi.spyOn(console, "error").mockImplementation(() => undefined)
    fetchMock.mockResolvedValueOnce(Response.json(supported))
    if (failure === "stale") fetchMock.mockResolvedValueOnce(Response.json({ status: "stale" }))
    else if (typeof failure === "number") fetchMock.mockResolvedValueOnce(Response.json({ detail: revision }, { status: failure }))
    else fetchMock.mockRejectedValueOnce(new Error(revision))
    openHandoff()
    submit()
    await screen.findByText(receipt)
    submit()
    expectNoProof()
    const message = failure === "stale" ? /交接已失效/ : failure === 401 || failure === 403 ? /无权/ : /核验失败/
    expect(await screen.findByText(message)).toBeVisible()
    expectNoProof()
    expect(document.body).not.toHaveTextContent(revision)
    const requests = fetchMock.mock.calls.filter(([url]) => url !== "/api/otel-events")
    expect(requests).toHaveLength(2)
    expect(JSON.stringify(log.mock.calls)).not.toContain(revision)
    log.mockRestore()
    for (const [url, options] of fetchMock.mock.calls) {
      if (url === "/api/otel-events") expect(options.body).not.toContain(revision)
    }
  })

  it("expires the proof after one minute without resubmitting", async () => {
    vi.useFakeTimers()
    fetchMock.mockResolvedValueOnce(Response.json(supported))
    openHandoff()
    await act(async () => submit())
    expect(screen.getByText(receipt)).toBeVisible()
    act(() => vi.advanceTimersByTime(60_000))
    expectNoProof()
    expect(fetchMock).toHaveBeenCalledTimes(1)
  })

  describe.each(["displayed", "pending"])("%s proof", (phase) => {
    it.each(["code", "return", "blur", "pagehide", "hidden", "customer", "tenant", "account", "role"])(
      "discards proof on %s even if cancellation is ignored", async (change) => {
        let respond!: (response: Response) => void
        fetchMock.mockReturnValueOnce(new Promise<Response>((resolve) => { respond = resolve }))
        const { rerender } = openHandoff()
        submit()
        if (phase === "displayed") {
          await act(async () => { respond(Response.json(supported)) })
          expect(screen.getByText(receipt)).toBeVisible()
        }
        if (change === "code") enter("a")
        if (change === "return") fireEvent.click(screen.getByRole("button", { name: "返回查询" }))
        if (change === "blur" || change === "pagehide") fireEvent(window, new Event(change))
        if (change === "hidden") {
          vi.spyOn(document, "hidden", "get").mockReturnValue(true)
          fireEvent(document, new Event("visibilitychange"))
        }
        if (change === "customer") rerender(<CustomerMemoryPanel customer={{ ...customer, id: receipt }} />)
        if (change === "tenant" || change === "account" || change === "role") {
          if (change === "tenant") session.user.tenantId = "shop2"
          if (change === "account") session.user.id = "owner2"
          if (change === "role") session.user.role = "clerk"
          rerender(<CustomerMemoryPanel customer={{ ...customer, tenant_id: session.user.tenantId }} />)
        }
        if (phase === "pending") {
          expect(fetchMock.mock.calls[0][1].signal.aborted).toBe(true)
          await act(async () => { respond(Response.json(supported)) })
        }
        expectNoProof()
        expect(fetchMock).toHaveBeenCalledTimes(1)
      },
    )
  })
})
