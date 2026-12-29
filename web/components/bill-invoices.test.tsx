import { describe, it, expect, vi, beforeEach } from "vitest"
import { render, screen, fireEvent, waitFor } from "@testing-library/react"
import * as api from "@/lib/api/invoices"
import { BillInvoices } from "./bill-invoices"

const tenant = vi.hoisted(() => ({ id: "t-1" }))
vi.mock("@/hooks/use-tenant-id", () => ({ useTenantId: () => tenant.id }))
const seenPresets: unknown[] = []
vi.mock("@/components/invoice-register-sheet", () => ({
  InvoiceRegisterSheet: ({ open, preset }: { open: boolean; preset?: { billId?: string } }) => {
    if (open) seenPresets.push(preset)
    return open ? <div>抽屉已打开:{preset?.billId}</div> : null
  },
}))
vi.mock("@/lib/api/invoices", async () => {
  const actual = await vi.importActual<typeof import("@/lib/api/invoices")>("@/lib/api/invoices")
  return { ...actual, listInvoices: vi.fn() }
})

const inv = (id: string, no: string, billId: string, amount: string) =>
  ({
    id,
    direction: "out",
    partner_id: "c-1",
    status: "issued",
    red_of_id: null,
    invoice_no: no,
    invoice_type: "数电普票",
    issue_date: "2026-10-10",
    links: [
      { bill_id: billId, bill_no: "SL-1", amount },
      { bill_id: "b-other", bill_no: "SL-2", amount: "9.00" },
    ],
  }) as unknown as api.Invoice

describe("BillInvoices", () => {
  beforeEach(() => {
    tenant.id = "t-1"
    vi.mocked(api.listInvoices).mockReset()
  })

  it("pairs each issue date with this bill even when the matching link is second, in one request", async () => {
    const items = ["2026-10-12", "2026-10-09", "2026-10-10"].map((issue_date, i) => {
      const row = inv(`i-${i}`, `FP-${i}`, "b-1", "120.00")
      return { ...row, issue_date, links: [...row.links].reverse() }
    })
    vi.mocked(api.listInvoices).mockResolvedValue({ items, total: items.length })
    render(<BillInvoices kind="sale" billId="b-1" partnerId="c-1" approved billDate="2026-10-10" />)
    await screen.findByText("FP-0")
    const labels = ["单据后 2 天开票", "单据前 1 天开票", "单据当日开票"]
    labels.forEach((label, i) => {
      const row = screen.getByText(`FP-${i}`).closest("li")
      expect(row?.textContent).toContain(label)
      expect(row?.textContent).toContain("¥120.00")
    })
    expect(api.listInvoices).toHaveBeenCalledTimes(1)
  })

  it("does not derive dates from void, reversed, reversing or unrelated invoices", async () => {
    const items: api.Invoice[] = [
      { ...inv("i-1", "VOID", "b-1", "10.00"), status: "void" },
      { ...inv("i-2", "RED", "b-1", "10.00"), status: "red" },
      { ...inv("i-3", "CREDIT", "b-1", "10.00"), red_of_id: "i-2" },
      inv("i-4", "UNRELATED", "b-2", "10.00"),
      { ...inv("i-5", "OTHER", "b-1", "10.00"), partner_id: "c-2" },
      { ...inv("i-6", "WRONG-DIRECTION", "b-1", "10.00"), direction: "in" },
      { ...inv("i-7", "VALID", "b-1", "10.00"), issue_date: "2026-10-12" },
    ]
    vi.mocked(api.listInvoices).mockResolvedValue({ items, total: items.length })
    render(<BillInvoices kind="sale" billId="b-1" partnerId="c-1" approved billDate="2026-10-10" />)
    expect(await screen.findByText("单据后 2 天开票")).toBeTruthy()
    expect(screen.queryByText("单据当日开票")).toBeNull()
    expect(screen.getByRole("alert")).toBeTruthy()
    expect(screen.getByRole("button", { name: "登记发票" })).toBeDisabled()
    expect(api.listInvoices).toHaveBeenCalledTimes(1)
  })

  it("shows the supplier invoice on the Shanghai purchase day and drops it on logout", async () => {
    const item = { ...inv("i-1", "PURCHASE", "b-1", "11.00"), direction: "in" as const, partner_id: "s-1" }
    vi.mocked(api.listInvoices).mockResolvedValue({ items: [item], total: 1 })
    const panel = () => <BillInvoices kind="purchase" billId="b-1" approved partnerId="s-1" billDate="2026-10-09T16:00:00Z" />
    const { rerender } = render(panel())
    expect(await screen.findByText("单据当日开票")).toBeTruthy()
    tenant.id = ""
    rerender(panel())
    expect(screen.queryByText("PURCHASE")).toBeNull()
    expect(api.listInvoices).toHaveBeenCalledTimes(1)
    tenant.id = "t-1"
  })

  it.each(["bill", "tenant"])("retires the previous source and date on a %s switch", async (scope) => {
    let resolve!: (value: { items: api.Invoice[]; total: number }) => void
    vi.mocked(api.listInvoices)
      .mockResolvedValueOnce({ items: [inv("i-old", "OLD", "b-1", "10.00")], total: 1 })
      .mockReturnValueOnce(new Promise((r) => (resolve = r)))
    const panel = (billId: string) => (
      <BillInvoices kind="sale" billId={billId} partnerId="c-1" approved billDate="2026-10-10" />
    )
    const { rerender } = render(panel("b-1"))
    expect(await screen.findByText("单据当日开票")).toBeTruthy()
    const billId = scope === "bill" ? "b-2" : "b-1"
    if (scope === "tenant") tenant.id = "t-2"
    rerender(panel(billId))
    expect(screen.queryByText("OLD")).toBeNull()
    expect(screen.queryByText("单据当日开票")).toBeNull()
    expect(api.listInvoices).toHaveBeenLastCalledWith(expect.objectContaining({ bill_id: billId, tenantId: tenant.id }))
    resolve({ items: [{ ...inv("i-new", "NEW", billId, "12.00"), issue_date: "2026-10-09" }], total: 1 })
    expect(await screen.findByText("单据前 1 天开票")).toBeTruthy()
    expect(screen.getByText("NEW")).toBeTruthy()
    expect(screen.queryByText("OLD")).toBeNull()
    expect(screen.queryByText("单据当日开票")).toBeNull()
    expect(api.listInvoices).toHaveBeenCalledTimes(2)
    tenant.id = "t-1"
  })

  it("queries by bill in one call, shows this bill's share, and opens the drawer with the bill preselected", async () => {
    vi.mocked(api.listInvoices).mockResolvedValue({ items: [inv("i-1", "FP0001", "b-1", "120.00")], total: 1 })
    render(<BillInvoices kind="sale" billId="b-1" partnerId="c-1" partnerName="老王花店" approved totalAmount="300.00" />)
    expect(await screen.findByText("FP0001")).toBeTruthy()
    expect(screen.getByText(/¥120\.00/)).toBeTruthy()
    expect(api.listInvoices).toHaveBeenCalledTimes(1)
    expect(vi.mocked(api.listInvoices).mock.calls[0][0]).toMatchObject({ bill_id: "b-1", status: "issued" })
    fireEvent.click(screen.getByRole("button", { name: "登记发票" }))
    expect(screen.getByText("抽屉已打开:b-1")).toBeTruthy()
  })

  it("hides the register shortcut once the linked amounts cover the bill total", async () => {
    vi.mocked(api.listInvoices).mockResolvedValue({ items: [inv("i-1", "FP0001", "b-1", "300.00")], total: 1 })
    render(<BillInvoices kind="sale" billId="b-1" partnerId="c-1" approved totalAmount="300.00" />)
    expect(await screen.findByText("FP0001")).toBeTruthy()
    expect(screen.queryByRole("button", { name: "登记发票" })).toBeNull()
  })

  it("shows the empty hint and keeps the shortcut for an uninvoiced bill", async () => {
    vi.mocked(api.listInvoices).mockResolvedValue({ items: [], total: 0 })
    render(<BillInvoices kind="sale" billId="b-1" partnerId="c-1" approved totalAmount="300.00" />)
    expect(await screen.findByText("还没有登记发票")).toBeTruthy()
    expect(screen.getByRole("button", { name: "登记发票" })).toBeTruthy()
  })

  it("renders nothing for a bill that is not approved", () => {
    const { container } = render(<BillInvoices kind="purchase" billId="b-1" partnerId="s-1" approved={false} />)
    expect(container.innerHTML).toBe("")
    expect(api.listInvoices).not.toHaveBeenCalled()
  })

  it("disables 登记发票 until the invoice list has loaded, then opens with a stable preset", async () => {
    let resolve!: (v: { items: api.Invoice[]; total: number }) => void
    vi.mocked(api.listInvoices).mockReturnValue(new Promise((r) => (resolve = r)))
    seenPresets.length = 0
    render(<BillInvoices kind="sale" billId="b-1" partnerId="c-1" partnerName="老王花店" approved billNo="SL-1" billDate="2026-10-10" totalAmount="300.00" />)
    expect((screen.getByRole("button", { name: "登记发票" }) as HTMLButtonElement).disabled).toBe(true)
    resolve({ items: [inv("i-1", "FP0001", "b-1", "120.00")], total: 1 })
    expect(await screen.findByText("FP0001")).toBeTruthy()
    await waitFor(() => expect((screen.getByRole("button", { name: "登记发票" }) as HTMLButtonElement).disabled).toBe(false))
    fireEvent.click(screen.getByRole("button", { name: "登记发票" }))
    await waitFor(() => expect(seenPresets.length).toBeGreaterThan(0))
    expect(new Set(seenPresets).size).toBe(1)
  })
})

describe("BillInvoices net of returns", () => {
  it("hides the register shortcut once the invoices cover what is left after returns", async () => {
    vi.mocked(api.listInvoices).mockResolvedValue({ items: [inv("i-1", "FP0001", "b-1", "200.00")], total: 1 })
    render(<BillInvoices kind="sale" billId="b-1" partnerId="c-1" approved totalAmount="300.00" returnedAmount="100.00" />)
    expect(await screen.findByText("FP0001")).toBeTruthy()
    expect(screen.queryByRole("button", { name: "登记发票" })).toBeNull()
  })
})
