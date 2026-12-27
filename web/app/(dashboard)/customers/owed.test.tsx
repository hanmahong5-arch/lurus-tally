import { describe, it, expect, vi, beforeEach } from "vitest"
import { act, render, screen, waitFor } from "@testing-library/react"

const session = vi.hoisted(() => ({ tenantId: "t", role: "owner" }))
vi.mock("next-auth/react", () => ({
  useSession: () => ({ data: { user: session }, status: "authenticated" }),
}))
vi.mock("sonner", () => ({ toast: { success: vi.fn(), error: vi.fn() } }))

const api = vi.hoisted(() => ({ listCustomers: vi.fn() }))
vi.mock("@/lib/api/customers", async (orig) => ({
  ...(await orig<typeof import("@/lib/api/customers")>()),
  ...api,
}))
const recv = vi.hoisted(() => ({ getReceivables: vi.fn() }))
vi.mock("@/lib/api/receivables", async (orig) => ({
  ...(await orig<typeof import("@/lib/api/receivables")>()),
  ...recv,
}))

import CustomersPage from "./page"

const zero = { unpaid: "0", b0_30: "0", b31_60: "0", b61_90: "0", b90p: "0", oldest_bill_date: "" }

describe("CustomersPage 欠款 column", () => {
  beforeEach(() => {
    vi.clearAllMocks()
    session.tenantId = "t"
    session.role = "owner"
    api.listCustomers.mockResolvedValue({
      items: [
        { id: "c-1", tenant_id: "t", name: "欠款客户" },
        { id: "c-2", tenant_id: "t", name: "清账客户" },
      ],
      total: 2,
    })
  })

  it("shows the amount as a link for a debtor and 无欠款 for the rest", async () => {
    recv.getReceivables.mockResolvedValue({
      direction: "ar",
      as_of: "2026-10-10",
      items: [{ ...zero, partner_id: "c-1", partner_name: "欠款客户", unpaid: "320.5" }],
      total: { ...zero, partner_id: null, partner_name: "合计", unpaid: "320.5" },
    })
    render(<CustomersPage />)
    const link = await screen.findByText("¥320.50")
    expect(link.closest("a")?.getAttribute("href")).toContain("/payments?partner=c-1")
    expect(screen.getByText("无欠款")).toBeInTheDocument()
  })

  it("falls back to a dash when the summary request fails", async () => {
    recv.getReceivables.mockRejectedValue(new Error("boom"))
    render(<CustomersPage />)
    await waitFor(() => expect(screen.getByText("清账客户")).toBeInTheDocument())
    await waitFor(() => expect(recv.getReceivables).toHaveBeenCalled())
    expect(screen.queryByText("无欠款")).not.toBeInTheDocument()
    expect(screen.getAllByText("—").length).toBeGreaterThanOrEqual(2)
  })

  it("syncs balances quietly and removes restricted data when access expires", async () => {
    const balance = (unpaid: string) => ({ items: [{ ...zero, partner_id: "c-1", unpaid }] })
    recv.getReceivables.mockResolvedValue(balance("321"))
    render(<CustomersPage />)
    await screen.findByText("¥321.00")
    vi.useFakeTimers()
    const refresh = () => act(async () => {
      window.dispatchEvent(new Event("focus"))
      await vi.advanceTimersByTimeAsync(300)
    })
    try {
      recv.getReceivables.mockResolvedValue(balance("355"))
      await refresh()
      expect(screen.getByText("¥355.00")).toBeInTheDocument()
      expect(api.listCustomers).toHaveBeenLastCalledWith(expect.objectContaining({ silent: true, retry: 0 }))
      api.listCustomers.mockRejectedValueOnce(new Error("offline"))
      recv.getReceivables.mockRejectedValueOnce(new Error("offline"))
      await refresh()
      expect(screen.getByText("¥355.00")).toBeInTheDocument()
      recv.getReceivables.mockRejectedValueOnce({ status: 403 })
      await refresh()
      expect(screen.queryByText("¥355.00")).toBeNull()
      expect(screen.getByText("欠款客户")).toBeInTheDocument()
      api.listCustomers.mockRejectedValueOnce({ status: 401 })
      await refresh()
      expect(screen.queryByText("欠款客户")).toBeNull()
    } finally {
      vi.useRealTimers()
    }
  })

  it("aborts reads and clears balances on a switch to a shop with an unknown role", async () => {
    recv.getReceivables.mockResolvedValue({ items: [{ ...zero, partner_id: "c-1", unpaid: "411" }] })
    const { rerender } = render(<CustomersPage />)
    await screen.findByText("¥411.00")
    session.tenantId = "another"
    session.role = ""
    api.listCustomers.mockResolvedValue({ items: [], total: 0 })
    rerender(<CustomersPage />)
    expect(screen.queryByText("¥411.00")).toBeNull()
    expect(api.listCustomers.mock.calls[0][0].signal.aborted).toBe(true)
    expect(recv.getReceivables.mock.calls[0][1].signal.aborted).toBe(true)
    await waitFor(() => expect(api.listCustomers).toHaveBeenLastCalledWith(expect.objectContaining({ tenantId: "another" })))
    expect(recv.getReceivables).toHaveBeenCalledTimes(1)
  })
})
