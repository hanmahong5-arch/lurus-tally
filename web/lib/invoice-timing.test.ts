import { describe, expect, it } from "vitest"
import { invoiceTiming, shopDay } from "./invoice-timing"

describe("invoice calendar", () => {
  it.each([
    ["2024-02-28", "2024-03-01", "单据后 2 天开票"],
    ["2024-03-01", "2024-02-29", "单据前 1 天开票"],
    ["2026-10-09T16:00:00Z", "2026-10-10", "单据当日开票"],
    ["2026-10-09T15:59:59.999Z", "2026-10-10", "单据后 1 天开票"],
    ["2026-10-10T00:00:00+08:00", "2026-10-10", "单据当日开票"],
  ])("uses the shop day for %s", (bill, issue, expected) => {
    expect(invoiceTiming(bill, issue)).toBe(expected)
  })

  it.each(["", "2026-02-29", "2024-02-30T00:00:00Z", "2026-01-01T00:00:00", "0000-01-01", "2026-1-1"])("rejects %s", value => {
    expect(shopDay(value)).toBeNull()
    expect(invoiceTiming("2026-01-01", value)).toBeNull()
  })
})
