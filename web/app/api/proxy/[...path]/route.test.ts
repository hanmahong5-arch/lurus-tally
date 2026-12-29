import { describe, it, expect, vi, afterEach } from "vitest"
import { NextRequest } from "next/server"
import { expectedScope, scopeHeaders, EXPECTED_SCOPE_HEADER } from "@/lib/expected-scope"

vi.mock("@/auth", () => ({
  auth: vi.fn().mockResolvedValue({ accessToken: "tok", user: { id: "u1", tenantId: "shop", role: "owner" } }),
}))

import { GET, POST } from "./route"

const scope = JSON.stringify(["u1", "shop", "owner"])
const bound = scopeHeaders(scope)

describe("proxy route", () => {
  afterEach(() => vi.unstubAllGlobals())

  it("uses the normalized role and requires a complete scope before dispatch", () => {
    const user = { id: "u1", tenantId: "shop", role: "manager" }
    expect(expectedScope({ ...user, isOwner: true })).toBe(scope)
    expect(expectedScope({ ...user, role: "admin" })).toBe(expectedScope(user))
    for (const invalid of [null, { ...user, id: "" }, { ...user, tenantId: " " },
      { ...user, role: undefined }, { ...user, role: "cashier" }]) {
      expect(expectedScope(invalid)).toBeNull()
    }
    const unicode = JSON.stringify(["\u95e8", "shop", "owner"])
    expect(new Headers(scopeHeaders(unicode)).get(EXPECTED_SCOPE_HEADER)).toBe(encodeURIComponent(unicode))
  })

  it.each(["chat", "plans?status=pending", "customer-memory/evidence", "customer-memory/source",
    "customer-memory/verify", "customer-memory/claim", "customer-memory/correct", "customer-memory/forget"])(
    "blocks stale views before reading or forwarding %s", async (path) => {
      const mock = vi.fn().mockResolvedValue(Response.json({}))
      vi.stubGlobal("fetch", mock)
      const get = path.startsWith("plans")
      const params = Promise.resolve({ path: ["ai", ...path.split("?")[0].split("/")] })
      const request = (headers: Record<string, string>) => new NextRequest("http://localhost/api/proxy/ai/" + path, {
        method: get ? "GET" : "POST", headers, body: get ? undefined : "private history",
      })
      for (const headers of [{}, { [EXPECTED_SCOPE_HEADER]: "%bad" }, ...[
        ["u2", "shop", "owner"], ["u1", "other", "owner"], ["u1", "shop", "manager"],
      ].map((fields) => scopeHeaders(JSON.stringify(fields)))]) {
        const req = request(headers)
        const res = await (get ? GET : POST)(req, { params })
        expect(res.status).toBe(403)
        expect(res.headers.get("cache-control")).toBe("no-store")
        expect(await res.json()).toEqual({ error: "ai_access_denied" })
        expect(req.bodyUsed).toBe(false)
        expect(mock).not.toHaveBeenCalled()
      }
      const res = await (get ? GET : POST)(request(bound), { params })
      expect(res.status).toBe(200)
      expect(res.headers.get("cache-control")).toBe("no-store")
      expect(mock).toHaveBeenCalledTimes(1)
      const init = mock.mock.calls[0][1]
      expect(init.headers.has(EXPECTED_SCOPE_HEADER)).toBe(false)
      expect(init.headers.get("Authorization")).toBe("Bearer tok")
    },
  )

  it("preserves the existing plan action contract", async () => {
    const mock = vi.fn().mockResolvedValue(Response.json({}))
    vi.stubGlobal("fetch", mock)
    const req = new NextRequest("http://localhost/api/proxy/ai/plans/id/confirm", { method: "POST" })
    const res = await POST(req, { params: Promise.resolve({ path: ["ai", "plans", "id", "confirm"] }) })
    expect(res.status).toBe(200)
    expect(mock).toHaveBeenCalledTimes(1)
  })

  it("returns 502 upstream_unreachable and forwards Idempotency-Key", async () => {
    const fetchMock = vi.fn().mockRejectedValue(new Error("ECONNREFUSED"))
    vi.stubGlobal("fetch", fetchMock)
    const req = new NextRequest("http://localhost/api/proxy/purchase-bills", {
      method: "POST",
      headers: { "content-type": "application/json", "idempotency-key": "key-1" },
      body: "{}",
    })
    const res = await POST(req, { params: Promise.resolve({ path: ["purchase-bills"] }) })
    expect(res.status).toBe(502)
    expect(await res.json()).toEqual({ error: "upstream_unreachable" })
    const init = fetchMock.mock.calls[0][1] as RequestInit
    expect((init.headers as Headers).get("Idempotency-Key")).toBe("key-1")
  })

  it("never stores customer evidence even when the upstream omits cache headers", async () => {
    const fetchMock = vi.fn().mockResolvedValue(new Response('{"status":"missing"}'))
    vi.stubGlobal("fetch", fetchMock)
    const req = new NextRequest("http://localhost/api/proxy/ai/customer-memory/evidence", { method: "POST", body: "{}", headers: bound })
    const res = await POST(req, { params: Promise.resolve({ path: ["ai", "customer-memory", "evidence"] }) })
    expect(res.headers.get("cache-control")).toBe("no-store")
    expect(fetchMock.mock.calls[0][1].cache).toBe("no-store")
  })

  it("rejects a replay key on erasure before contacting the backend", async () => {
    const mock = vi.fn()
    vi.stubGlobal("fetch", mock)
    const req = new NextRequest("http://localhost/api/proxy/ai/customer-memory/forget", {
      method: "POST", body: "{}", headers: { ...bound, "Idempotency-Key": "replay" },
    })
    const res = await POST(req, { params: Promise.resolve({ path: ["ai", "customer-memory", "forget"] }) })
    expect(res.status).toBe(400)
    expect(res.headers.get("cache-control")).toBe("no-store")
    expect(mock).not.toHaveBeenCalled()
  })

  it.each([200, 202, 409, 502])("keeps erasure scoped and never follows redirects (%i)", async (status) => {
    const mock = vi.fn()
    if (status === 502) mock.mockRejectedValueOnce(new TypeError("redirect"))
    else mock.mockResolvedValueOnce(Response.json({ status: "online_checked" }, { status }))
    vi.stubGlobal("fetch", mock)
    const body = JSON.stringify({ expected_shop_id: "shop", confirm: "all_versions" })
    const req = new NextRequest("http://localhost/api/proxy/ai/customer-memory/forget", {
      method: "POST", body, headers: { ...bound, "X-Tenant-ID": "untrusted" },
    })
    const res = await POST(req, { params: Promise.resolve({ path: ["ai", "customer-memory", "forget"] }) })
    expect(mock).toHaveBeenCalledTimes(1)
    const init = mock.mock.calls[0][1]
    expect(init).toMatchObject({ method: "POST", redirect: "error", cache: "no-store", body })
    expect(init.headers.get("Authorization")).toBe("Bearer tok")
    expect(init.headers.has("X-Tenant-ID")).toBe(false)
    expect(init.headers.has("Idempotency-Key")).toBe(false)
    expect(res.status).toBe(status === 202 ? 502 : status)
    expect(res.headers.get("cache-control")).toBe("no-store")
  })

  it("passes Content-Disposition through so export filenames survive", async () => {
    const fetchMock = vi.fn().mockResolvedValue(
      new Response("a,b", {
        status: 200,
        headers: {
          "content-type": "text/csv; charset=utf-8",
          "content-disposition": 'attachment; filename="bills-20261010.csv"',
        },
      }),
    )
    vi.stubGlobal("fetch", fetchMock)
    const req = new NextRequest("http://localhost/api/proxy/exports/bills.csv", { method: "GET" })
    const res = await GET(req, { params: Promise.resolve({ path: ["exports", "bills.csv"] }) })
    expect(res.status).toBe(200)
    expect(res.headers.get("content-disposition")).toBe('attachment; filename="bills-20261010.csv"')
  })

  it("passes X-Request-Id through so web_error reports can carry it", async () => {
    const fetchMock = vi.fn().mockResolvedValue(
      new Response("{}", { status: 500, headers: { "content-type": "application/json", "x-request-id": "req-abc" } }),
    )
    vi.stubGlobal("fetch", fetchMock)
    const req = new NextRequest("http://localhost/api/proxy/bills", { method: "GET" })
    const res = await GET(req, { params: Promise.resolve({ path: ["bills"] }) })
    expect(res.status).toBe(500)
    expect(res.headers.get("x-request-id")).toBe("req-abc")
  })
})
