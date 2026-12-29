import { shanghaiToday } from "./date-range"

// Keep date-only values literal. Bill timestamps refer to the shop's calendar.
export function shopDay(value?: string): string | null {
  if (!value || !/^(?!0000)\d{4}-\d{2}-\d{2}(?:T(?:[01]\d|2[0-3]):[0-5]\d:[0-5]\d(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2}))?$/.test(value)) return null
  const day = value.slice(0, 10)
  const stamp = Date.parse(value)
  if (!Number.isFinite(stamp) || new Date(day).toISOString().slice(0, 10) !== day) return null
  return value === day ? day : shanghaiToday(new Date(stamp))
}

export function invoiceTiming(billDate: string | undefined, issueDate: string) {
  const bill = shopDay(billDate)
  const issue = shopDay(issueDate)
  if (!bill || !issue || issue !== issueDate) return null
  const gap = (Date.parse(issue) - Date.parse(bill)) / 86400000
  if (gap === 0) return "单据当日开票"
  return `单据${gap < 0 ? "前" : "后"} ${Math.abs(gap)} 天开票`
}
