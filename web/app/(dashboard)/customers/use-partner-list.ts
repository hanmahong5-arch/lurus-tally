import { useEffect, useState } from "react"
import { isAccessError, useLiveRead } from "@/hooks/use-live-read"
import type { CustomerListParams } from "@/lib/api/customers"
import { extractApiError } from "@/lib/api/errors"
import { getReceivables, unpaidByPartner, type ReceivableDirection } from "@/lib/api/receivables"

export function usePartnerList<T>(
  list: (params: CustomerListParams) => Promise<{ items: T[]; total: number }>,
  direction: ReceivableDirection,
  tenantId: string | undefined,
  fetchMoney: boolean,
  pageSize: number,
) {
  const [items, setItems] = useState<T[]>([])
  const [total, setTotal] = useState(0)
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState<string | null>(null)
  const [denied, setDenied] = useState(false)
  const [q, handleSearchChange] = useState("")
  const [query, setQuery] = useState("")
  const [offset, setOffset] = useState(0)
  const [tick, setTick] = useState(0)
  const [owed, setOwed] = useState<Map<string, string> | null>(null)
  const [owedTick, setOwedTick] = useState(0)

  // Cancel the old request on the first keystroke. Commit the page and query together.
  const pending = q !== query
  useEffect(() => {
    if (!pending) return
    const timer = setTimeout(() => {
      setOffset(0)
      setQuery(q)
    }, 300)
    return () => clearTimeout(timer)
  }, [pending, q])

  useLiveRead(async (signal, cancelled, background) => {
    if (pending) return
    if (!background) setLoading(true)
    try {
      const res = await list({
        tenantId, q: query || undefined, limit: pageSize, offset, signal,
        retry: background ? 0 : 2, silent: background,
      })
      if (cancelled()) return
      setDenied(false)
      setError(null)
      setTotal(res.total)
      setItems(res.items ?? [])
      if (offset > 0 && offset >= res.total) {
        setOffset(Math.max(0, Math.ceil(res.total / pageSize) - 1) * pageSize)
      }
    } catch (e) {
      if (cancelled() || (background && !isAccessError(e))) return
      setItems([])
      setTotal(0)
      setError(extractApiError(e).message)
      if (isAccessError(e)) setDenied(true)
    } finally {
      if (!cancelled()) setLoading(false)
    }
  }, [tenantId, list, pageSize, pending, query, offset, tick])

  // Balances cover all partners. Paging and text search must not refetch them.
  useLiveRead(async (signal, cancelled) => {
    if (!fetchMoney || denied) {
      setOwed(null)
      return
    }
    try {
      const summary = await getReceivables(direction, { tenantId, signal, retry: 0, silent: true })
      if (!cancelled()) setOwed(unpaidByPartner(summary))
    } catch (e) {
      if (!cancelled() && isAccessError(e)) setOwed(null)
    }
  }, [tenantId, direction, fetchMoney, denied, owedTick])

  return {
    items, total, loading, error, denied, q, offset, setOffset, handleSearchChange,
    owed: fetchMoney && !denied ? owed : null,
    refresh: () => setTick((n) => n + 1),
    refreshOwed: () => setOwedTick((n) => n + 1),
  }
}
