"use client"

import type { DependencyList } from "react"
import { useAbortableEffect } from "./useAbortableEffect"
import { listenForWorkspaceChange } from "@/lib/workspace-refresh"

export function isAccessError(error: unknown): boolean {
  return typeof error === "object" && error !== null && "status" in error &&
    (error.status === 401 || error.status === 402 || error.status === 403)
}

// Only opt in read-only projections. One request at a time per query, with
// at most one follow-up if the server changed while the request was in flight.
export function useLiveRead(
  read: (signal: AbortSignal, cancelled: () => boolean, background: boolean) => Promise<void> | void,
  deps: DependencyList,
): void {
  useAbortableEffect((signal, cancelled) => {
    let timer: ReturnType<typeof setTimeout> | undefined
    let queued = false
    let busy = false
    let pending = false
    const visible = () => document.visibilityState !== "hidden" && navigator.onLine !== false

    function schedule(soon: boolean) {
      if (queued && visible()) return
      clearTimeout(timer)
      queued = false
      if (cancelled() || !visible()) return
      queued = soon
      timer = setTimeout(() => {
        queued = false
        if (visible() && !cancelled()) void run(true)
      }, soon ? 250 : 45_000)
    }

    async function run(background: boolean) {
      busy = true
      pending = false
      try {
        await read(signal, cancelled, background)
      } finally {
        busy = false
        schedule(pending)
      }
    }

    function refresh() {
      if (busy) pending = true
      else schedule(true)
    }
    function onPageShow(event: PageTransitionEvent) {
      if (event.persisted) refresh()
    }

    const unsubscribe = listenForWorkspaceChange(refresh)
    document.addEventListener("visibilitychange", refresh)
    window.addEventListener("focus", refresh)
    window.addEventListener("online", refresh)
    window.addEventListener("offline", refresh)
    window.addEventListener("pageshow", onPageShow)
    void run(false)
    return () => {
      clearTimeout(timer)
      unsubscribe()
      document.removeEventListener("visibilitychange", refresh)
      window.removeEventListener("focus", refresh)
      window.removeEventListener("online", refresh)
      window.removeEventListener("offline", refresh)
      window.removeEventListener("pageshow", onPageShow)
    }
  }, deps)
}
