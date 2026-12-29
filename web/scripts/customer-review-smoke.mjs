// Launched by TestCustomerReviewBrowser with a disposable local Tally backend.
import { createServer } from "node:http"
import { once } from "node:events"
import next from "next"
import { startIssuer } from "./customer-review-issuer.mjs"
import { chromium, expect } from "@playwright/test"

const [shop, customer, evidence, actor] = process.argv.slice(2)
if (!process.env.BACKEND_URL?.startsWith("http://127.0.0.1:") || !evidence) throw Error("local test fixture required")
let handle
const server = createServer((req, res) => handle(req, res))
server.listen(0, "127.0.0.1")
await once(server, "listening")
const port = server.address().port
// Next normalizes loopback callbacks to localhost. Use one origin throughout
// the OIDC code flow so the registered redirect URI is identical at exchange.
const baseURL = "http://localhost:" + port
process.env.AUTH_URL = baseURL
const mode = process.env.TALLY_TEST_REVIEW_MODE
const production = mode === "production" || mode === "recovery"
const issuer = production ? await startIssuer(baseURL, actor) : null
if (issuer) console.log("REVIEW_ISSUER", issuer.issuer)
process.env.OIDC_ISSUER = issuer?.issuer ?? process.env.BACKEND_URL
process.env.OIDC_CLIENT_ID = issuer?.clientId ?? "local-fixture"
process.env.OIDC_CLIENT_SECRET = issuer?.clientSecret ?? "unused"
const app = next({ dev: !production, hostname: "127.0.0.1", port })
const stage = name => console.log("REVIEW_STAGE", name)
const timings = { mode }
let started
const elapsed = () => Math.round(performance.now() - started)
let browser, page
try {
  stage("prepare")
  await app.prepare()
  handle = app.getRequestHandler()
  browser = await chromium.launch({ executablePath: process.env.TALLY_TEST_CHROMIUM || undefined })
  const context = await browser.newContext({ baseURL, serviceWorkers: "block", hasTouch: true, viewport: { width: 390, height: 844 } })
  page = await context.newPage()
  page.setDefaultTimeout(20000)
  page.on("request", req => {
    if (req.isNavigationRequest() && new URL(req.url()).pathname === "/customers" && !started) {
      started = performance.now()
      stage("customers")
    }
  })
  page.on("response", res => {
    const path = new URL(res.url()).pathname
    if (["/login", "/api/auth/callback/oidc", "/customers", "/api/proxy/tenant/cashier-mode", "/api/proxy/customers"].includes(path)) {
      stage(path + " " + res.status())
    }
  })
  const first = page.getByText("青松商行", { exact: true }).first()
  stage("sign-in")
  if (production) {
    const providerResponse = await page.request.get("/api/auth/providers")
    stage("providers " + providerResponse.status())
    const providers = await providerResponse.json()
    expect(Object.keys(providers)).toEqual(["oidc"])
    stage("login-navigation")
    await page.goto("/login?callbackUrl=%2Fcustomers")
    await page.getByRole("button", { name: "使用 Lurus 账户登录" }).click()
    await page.waitForURL(url => url.pathname === "/customers" || url.pathname === "/api/auth/error")
    expect(new URL(page.url()).pathname).toBe("/customers")
  } else {
    const { csrfToken } = await (await page.request.get("/api/auth/csrf")).json()
    const login = await page.request.post("/api/auth/callback/credentials", {
      form: { csrfToken, email: "pilot@tally.test", tenantId: shop, callbackUrl: "/customers" },
      maxRedirects: 0,
    })
    expect(login.status()).toBe(302)
    expect(new URL(login.headers().location, baseURL).pathname).toBe("/customers")
    if (mode === "dev") {
      const compiled = await page.request.get("/customers", { timeout: 60000, maxRedirects: 0 })
      expect(compiled.status()).toBe(200)
      await compiled.dispose()
    }
    await page.goto("/customers", { timeout: 60000 })
  }
  if (mode === "recovery") {
    stage("retry")
    await expect(page.getByRole("alert").filter({ hasText: "收银模式" })).toBeVisible()
    await expect(first).toHaveCount(0)
    const retry = page.getByRole("button", { name: "重试", exact: true })
    if (process.env.TALLY_TEST_SCREENSHOT) await page.screenshot({ path: process.env.TALLY_TEST_SCREENSHOT + ".retry.png" })
    await retry.tap()
  }
  await first.click()
  const panel = page.getByRole("region", { name: "客户记忆" })
  const attribute = panel.getByRole("combobox")
  await expect(attribute).toBeEnabled()
  expect(started).toBeDefined()
  timings.firstMs = elapsed()
  const profileQuery = process.env.TALLY_TEST_QUERY_TIMING === "1"
  if (profileQuery) {
    await page.addInitScript(() => {
      // Compare the very same control at selection and dispatch without
      // introducing an extra roundtrip between those two interactions.
      let target, startX
      document.addEventListener("change", event => {
        if (event.target.getAttribute("aria-label") !== "记忆属性") return
        target = event.target.parentElement.querySelector("button")
        startX = target.getBoundingClientRect().x
      }, true)
      document.addEventListener("click", event => {
        if (target?.contains(event.target) && window.queryShift === undefined) {
          window.queryShift = Math.round(Math.abs(startX - target.getBoundingClientRect().x))
        }
      }, true)
    })
  }
  stage("reload")
  started = performance.now()
  await page.reload()
  await first.click()
  await expect(attribute).toBeEnabled()
  timings.reloadMs = elapsed()
  // Never move focus away from a live customer proof. Seed the other tab
  // before lookup, then check the mounted transcript before any reload.
  const tabs = process.env.TALLY_TEST_REVIEW_TABS === "1"
  if (tabs && (process.env.TALLY_TEST_REVIEW_TIMEOUT !== "1" || process.env.TALLY_TEST_CORRECT !== "1" ||
    !["1", "lost"].includes(process.env.TALLY_TEST_FORGET))) throw Error("incomplete two-tab fixture")
  const chat = tabs ? await context.newPage() : null
  const chatAnswer = "请核对客户档案。"
  const chatInput = chat?.getByPlaceholder("问我关于库存、销售、客户的问题...")
  const history = () => chat.evaluate(() => localStorage.getItem("tally_ai_history"))
  async function askFresh(question) {
    await chatInput.fill(question)
    const sent = chat.waitForRequest(r => r.method() === "POST" && r.url().endsWith("/api/proxy/ai/chat"))
    await chatInput.press("Enter")
    const body = (await sent).postDataJSON()
    expect(body.message).toBe(question)
    expect(body.history).toEqual([])
    await expect(chat.getByText(chatAnswer).first()).toBeVisible()
    await expect.poll(history).toContain(question)
    await expect.poll(history).toContain(chatAnswer)
  }
  async function expectCleared() {
    await expect(chatInput).toBeEnabled()
    await expect(chat.getByText(chatAnswer)).toHaveCount(0)
    await expect(chat.getByText(/青松商行还是/)).toHaveCount(0)
    await expect.poll(history).toBeNull()
  }
  async function checkReloadAndAsk(question) {
    await chat.bringToFront()
    await expectCleared()
    const probe = chat.waitForResponse(r => new URL(r.url()).pathname === "/api/proxy/ai/plans")
    await chat.reload()
    expect((await probe).status()).toBe(200)
    await expectCleared()
    await askFresh(question)
    await page.bringToFront()
  }
  if (chat) {
    stage("tabs-seed")
    await chat.goto("/ai")
    await askFresh("青松商行还是月结30天吗？")
    await page.bringToFront()
  }
  const revision = process.env.TALLY_TEST_HANDOFF_REVISION
  const verifyHandoff = async metric => {
    if (!revision) return
    stage(metric)
    await panel.getByRole("button", { name: "核验交接" }).tap()
    const code = panel.getByLabel("交接码", { exact: true })
    const verify = panel.getByRole("button", { name: "核验付款方式" })
    await code.fill(revision)
    const route = "**/api/proxy/ai/customer-memory/verify"
    const response = page.waitForResponse(route)
    const start = performance.now()
    await verify.tap()
    const result = await response
    expect(result.status()).toBe(200)
    expect(result.headers()["cache-control"]).toContain("no-store")
    expect(result.request().postDataJSON()).toEqual({ customer_id: customer, revision })
    await expect(code).toHaveValue("")
    if (metric === "handoffMs") {
      await expect(panel).toContainText("月结30天")
      await expect(panel).toContainText(evidence)
      timings[metric] = Math.round(performance.now() - start)
      expect(await panel.evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true)
      await page.evaluate(() => window.dispatchEvent(new Event("blur")))
      await expect(panel).not.toContainText(evidence)
      await page.route(route, r => r.abort())
      await code.fill(revision)
      await verify.tap()
      await expect(panel).toContainText("核验失败")
      await page.unroute(route)
    } else {
      await expect(panel).toContainText("交接已失效")
      timings[metric] = Math.round(performance.now() - start)
      await expect(panel).not.toContainText(currentID)
    }
    await expect(panel).not.toContainText(evidence)
    await expect(panel).not.toContainText(/月结30天|到店刷卡|货到付款/)
    expect(await page.evaluate(token =>
      [location.href, document.documentElement.outerHTML, JSON.stringify(localStorage), JSON.stringify(sessionStorage)]
        .some(text => text.includes(token)), revision)).toBe(false)
    await panel.getByRole("button", { name: "返回查询" }).tap()
  }
  if (process.env.TALLY_TEST_INBOX === "1") {
    stage("claim")
    await panel.getByRole("button", { name: "核验交接" }).tap()
    const claim = panel.getByRole("button", { name: "领取并核验 Forge 交接" })
    for (const firstClaim of [true, false]) {
      const response = page.waitForResponse("**/api/proxy/ai/customer-memory/claim")
      const start = performance.now()
      await claim.tap()
      const result = await response
      expect(result.status()).toBe(200)
      expect(result.headers()["cache-control"]).toContain("no-store")
      expect(result.request().postDataJSON()).toEqual({ customer_id: customer })
      if (firstClaim) {
        await expect(panel).toContainText("月结30天")
        await expect(panel).toContainText(evidence)
        timings.claimMs = Math.round(performance.now() - start)
        expect(await panel.evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true)
      } else {
        await expect(panel).toContainText("暂无可领取的交接")
        await expect(panel).not.toContainText(evidence)
        await expect(panel).not.toContainText("月结30天")
      }
    }
    await panel.getByRole("button", { name: "返回查询" }).tap()
  }
  await verifyHandoff("handoffMs")
  await attribute.selectOption("payment_method")
  stage("evidence")
  started = performance.now()
  const isEvidence = r => r.url().endsWith("/customer-memory/evidence")
  let sentAt, receivedAt
  if (profileQuery) {
    const onRequest = req => {
      if (!isEvidence(req)) return
      sentAt = elapsed()
      page.off("request", onRequest)
    }
    page.on("request", onRequest)
  }
  const call = page.waitForResponse(isEvidence).then(response => {
    if (profileQuery) receivedAt = elapsed()
    return response
  })
  await panel.getByRole("button", { name: "查询" }).click()
  const res = await call
  expect(res.status()).toBe(200)
  expect(res.headers()["cache-control"]).toContain("no-store")
  await expect(panel).toContainText("月结30天")
  await expect(panel).toContainText(evidence)
  timings.evidenceMs = elapsed()
  if (profileQuery) {
    expect(sentAt).toBeGreaterThanOrEqual(0)
    expect(receivedAt).toBeGreaterThanOrEqual(sentAt)
    timings.dispatchMs = sentAt
    timings.headersMs = receivedAt - sentAt
    timings.visibleMs = timings.evidenceMs - receivedAt
    timings.shiftPx = await page.evaluate(() => window.queryShift)
    expect(timings.shiftPx).toBeGreaterThanOrEqual(0)
  }
  const scopeHeader = "X-Tally-Expected-Scope"
  const scope = await res.request().headerValue(scopeHeader)
  if (!scope) throw Error("missing expected scope")
  if (chat) {
    stage("tabs-stale-scope")
    const [user, tenant, role] = JSON.parse(decodeURIComponent(scope))
    for (const mismatch of [[user + "-other", tenant, role], [user, tenant + "-other", role], [user, tenant, "manager"]]) {
      const denied = await page.request.post("/api/proxy/ai/customer-memory/evidence", {
        headers: { [scopeHeader]: encodeURIComponent(JSON.stringify(mismatch)) },
        data: res.request().postDataJSON(), maxRedirects: 0,
      })
      expect(denied.status()).toBe(403)
      expect(denied.headers()["cache-control"]).toContain("no-store")
      expect(await denied.json()).toEqual({ error: "ai_access_denied" })
      await denied.dispose()
    }
  }
  if (process.env.TALLY_TEST_REVIEW_TIMEOUT === "1") {
    stage("evidence-timeout")
    const route = "**/api/proxy/ai/customer-memory/evidence"
    let attempts = 0
    let release
    const held = new Promise(resolve => { release = resolve })
    await page.route(route, async request => {
      attempts++
      await held
      await request.abort().catch(() => {})
    })
    started = performance.now()
    try {
      await panel.getByRole("button", { name: "重新查询" }).tap()
      await expect(panel).not.toContainText(evidence)
      await expect(panel).toContainText("查询超时", { timeout: 15000 })
      timings.timeoutMs = elapsed()
      expect(attempts).toBe(1)
      await expect(panel).not.toContainText("暂无相关记录")
      await expect(panel).not.toContainText("月结30天")
      if (process.env.TALLY_TEST_SCREENSHOT) await panel.screenshot({ path: process.env.TALLY_TEST_SCREENSHOT + ".timeout.png" })
    } finally {
      release()
      await page.unroute(route)
    }
    started = performance.now()
    await panel.getByRole("button", { name: "重新查询" }).tap()
    await expect(panel).toContainText(evidence)
    timings.retryMs = elapsed()
  }
  stage("source")
  const sourceButton = panel.getByRole("button", { name: "查看来源" })
  const read = page.waitForResponse(r => r.url().endsWith("/customer-memory/source"))
  started = performance.now()
  await sourceButton.tap()
  const source = await read
  expect(source.status()).toBe(200)
  expect(source.headers()["cache-control"]).toContain("no-store")
  await expect(panel.locator("blockquote")).toHaveText("青松商行约定月结30天 📆")
  await expect(panel.locator("mark")).toHaveText("月结30天")
  await expect(panel.locator("time")).toBeVisible()
  timings.sourceMs = elapsed()
  if (process.env.TALLY_TEST_SCREENSHOT) await page.screenshot({ path: process.env.TALLY_TEST_SCREENSHOT })
  let currentID = evidence
  let currentValue = "月结30天"
  if (process.env.TALLY_TEST_CORRECT === "1") {
    stage("correct")
    const preview = async value => {
      await panel.getByRole("button", { name: "更正记忆" }).tap()
      await panel.getByRole("textbox", { name: "新值" }).fill(value)
      await panel.getByRole("button", { name: "核对更正" }).tap()
      await expect(panel).toContainText(currentValue)
      await expect(panel).toContainText(value)
    }
    const submit = panel.getByRole("button", { name: "确认更正" })
    const route = "**/api/proxy/ai/customer-memory/correct"
    await preview("到店刷卡")
    if (process.env.TALLY_TEST_SCREENSHOT) await page.screenshot({ path: process.env.TALLY_TEST_SCREENSHOT + ".preview.png" })
    const receipt = page.waitForResponse(route)
    await submit.tap()
    const applied = await receipt
    expect(applied.status()).toBe(200)
    expect(applied.headers()["cache-control"]).toContain("no-store")
    await expect(panel).toContainText("已更正并核实")
    currentID = (await applied.json()).evidence_id
    currentValue = "到店刷卡"
    expect(currentID).not.toBe(evidence)
    await expect(panel).toContainText(currentID)
    await expect(panel).toContainText(currentValue)
    if (chat) {
      stage("tabs-corrected")
      await expectCleared()
    }
    await sourceButton.tap()
    await expect(panel.locator("blockquote")).toContainText(currentValue)
    // Lose only the response to an actual committed correction. A manual
    // read must recover it, with no second POST.
    stage("lost-response")
    await preview("货到付款")
    let attempts = 0
    let saved
    await page.route(route, async request => {
      attempts++
      const response = await request.fetch({ maxRetries: 0 })
      saved = await response.json()
      await request.abort("failed")
    })
    await submit.tap()
    await expect(panel).toContainText("更正结果未核实")
    await expect(panel).not.toContainText(currentValue)
    expect(saved?.status).toBe("applied")
    await panel.getByRole("button", { name: "重新查询" }).tap()
    currentID = saved.evidence_id
    currentValue = "货到付款"
    await expect(panel).toContainText(currentValue)
    await expect(panel).toContainText(currentID)
    expect(attempts).toBe(1)
    await page.unroute(route)
    await verifyHandoff("staleAfterCorrectionMs")
  }
  await page.getByRole("button", { name: "关闭", exact: true }).tap()
  await expect(panel).toHaveCount(0)
  await page.getByText("云帆商行", { exact: true }).first().click()
  await expect(panel).toBeVisible()
  await expect(panel).not.toContainText(currentValue)
  await page.keyboard.press("Escape")
  await expect(panel).toHaveCount(0)
  if (chat) {
    stage("tabs-reload-after-correction")
    await checkReloadAndAsk("青松商行还是货到付款吗？")
  }
  if (mode === "recovery") {
    // Simulate a complete document whose client runtime never starts.
    // The recovery action must be present without any React handler.
    stage("no-runtime")
    const chunks = "**/_next/static/chunks/**"
    let blocked = 0
    await page.route(chunks, route => {
      blocked++
      return route.abort()
    })
    await page.reload()
    expect(blocked).toBeGreaterThan(0)
    await expect(first).toHaveCount(0)
    const refresh = page.getByRole("link", { name: "刷新页面" })
    await expect(refresh).toBeVisible()
    await expect(refresh.locator("..")).toHaveCSS("opacity", "1")
    if (process.env.TALLY_TEST_SCREENSHOT) await page.screenshot({ path: process.env.TALLY_TEST_SCREENSHOT + ".stalled.png" })
    await page.unroute(chunks)
    await refresh.tap()
    stage("native-refresh")
  }
  await first.click()
  await panel.getByRole("combobox").selectOption("payment_method")
  await panel.getByRole("button", { name: "查询" }).click()
  await expect(sourceButton).toBeVisible()
  await expect(panel).toContainText(currentID)
  const eraseBody = { expected_shop_id: shop, customer_id: customer, attribute: "payment_method", confirm: "all_versions" }
  const forgetMode = process.env.TALLY_TEST_FORGET
  let forgetAttempts = 0
  if (chat) {
    stage("tabs-before-erase")
    await expect(chat.getByText(chatAnswer).first()).toBeVisible()
    await expect.poll(history).toContain("货到付款")
  }
  if (forgetMode === "1" || forgetMode === "lost") {
    stage("forget-" + forgetMode)
    page.on("request", req => { if (req.url().endsWith("/customer-memory/forget")) forgetAttempts++ })
    const open = panel.getByRole("button", { name: "删除此属性的记忆" })
    const confirm = panel.getByRole("button", { name: "确认删除全部版本", exact: true })
    await open.tap()
    await expect(confirm).toBeDisabled()
    await expect(panel).not.toContainText(currentValue)
    await panel.getByRole("button", { name: "取消删除" }).tap()
    await expect(confirm).toHaveCount(0)
    expect(forgetAttempts).toBe(0)
    await panel.getByRole("button", { name: "查询", exact: true }).tap()
    await open.tap()
    await panel.getByRole("checkbox").check()
    await expect(confirm).toBeEnabled()
    await expect(panel).toContainText(shop)
    await expect(panel).toContainText(customer)
    expect(await panel.evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true)
    if (process.env.TALLY_TEST_SCREENSHOT) await panel.screenshot({ path: process.env.TALLY_TEST_SCREENSHOT + ".forget.png" })
    if (forgetMode === "lost") {
      let committed
      await page.route("**/api/proxy/ai/customer-memory/forget", async route => {
        const res = await route.fetch({ maxRetries: 0, maxRedirects: 0 })
        committed = await res.json()
        await route.abort("failed")
      })
      await confirm.tap()
      await expect(panel).toContainText("删除结果未核实")
      expect(committed.status).toBe("online_checked")
      expect(committed.erased).toBeGreaterThan(0)
      await expect(confirm).toHaveCount(0)
    } else {
      const reply = page.waitForResponse(r => r.url().endsWith("/customer-memory/forget"))
      started = performance.now()
      await confirm.tap()
      const erased = await reply
      expect(erased.status()).toBe(200)
      expect(erased.request().postDataJSON()).toEqual(eraseBody)
      expect(erased.headers()["cache-control"]).toContain("no-store")
      const receipt = await erased.json()
      expect(receipt.erased).toBeGreaterThan(0)
      await expect(panel).toContainText("已删除 " + receipt.erased + " 条在线记忆")
      timings.forgetMs = elapsed()
      if (receipt.receipt_sha256) await expect(panel).toContainText(receipt.receipt_sha256)
    }
  } else {
    // Another client erases the fact between viewing a receipt and opening it.
    const erased = await page.request.post("/api/proxy/ai/customer-memory/forget", {
      headers: { [scopeHeader]: scope }, data: eraseBody, maxRedirects: 0,
    })
    expect(erased.status()).toBe(200)
    await sourceButton.tap()
    await expect(panel).toContainText("记录已变更或失效")
  }
  await expect(panel).not.toContainText(currentID)
  await expect(panel).not.toContainText(currentValue)
  await panel.getByRole("button", { name: "重新查询" }).tap()
  await expect(panel).toContainText("暂无相关记录")
  await expect(panel).not.toContainText(currentID)
  if (forgetMode === "lost" || forgetMode === "1") {
    expect(forgetAttempts).toBe(1)
    timings.forgetAttempts = forgetAttempts
    timings.lostForgetResponse = forgetMode === "lost"
  }
  await verifyHandoff("staleAfterEraseMs")
  if (chat) {
    stage("tabs-erased")
    await expectCleared()
    stage("tabs-reload-after-erasure")
    await checkReloadAndAsk("当前有哪些客户？")
    await chat.getByRole("button", { name: "清空对话" }).click()
    await expectCleared()
    await chat.close()
    timings.tabsChecked = true
  }
  if (process.env.TALLY_TEST_REVIEW_TIMEOUT === "1") {
    stage("chat-recall")
    await page.goto("/ai")
    const input = page.getByPlaceholder("问我关于库存、销售、客户的问题...")
    await input.fill("客户的偏好是什么？")
    await input.press("Enter")
    await expect(page.getByText("请核对客户档案。").first()).toBeVisible()
    await expect(page.getByText("记忆检索不完整，请核对关键信息。").first()).toBeVisible()
    if (process.env.TALLY_TEST_SCREENSHOT) await page.screenshot({ path: process.env.TALLY_TEST_SCREENSHOT + ".chat.png" })
    await page.reload()
    await expect(page.getByText("请核对客户档案。").first()).toBeVisible()
    await expect(page.getByText("记忆检索不完整，请核对关键信息。")).toHaveCount(0)
    timings.chatStatusChecked = true
  }
  console.log("REVIEW_RESULT", JSON.stringify(timings))
} catch (error) {
  const networkCode = String(error.message).match(/\b(?:ECONNRESET|ECONNREFUSED|ETIMEDOUT|ERR_UNSAFE_PORT|ERR_CONNECTION_REFUSED)\b/)?.[0]
  stage("failed " + error.name + (networkCode ? " " + networkCode : ""))
  if (page && process.env.TALLY_TEST_SCREENSHOT) {
    stage("hydration " + JSON.stringify(await page.evaluate(() => ({
      ready: document.readyState,
      scripts: Array.from(document.scripts).filter(s => s.src).map(s => new URL(s.src).pathname),
      resources: performance.getEntriesByType("resource").filter(r => r.name.includes("/chunks/")).map(r => [new URL(r.name).pathname, r.transferSize]),
    })).catch(() => "page unavailable")))
    await page.screenshot({ path: process.env.TALLY_TEST_SCREENSHOT + ".failure.png", timeout: 3000 }).catch(() => {})
  }
  // Raw failures can include login URLs. Report only a stage and error type.
  process.exitCode = 1
} finally {
  await browser?.close()
  issuer?.close()
  server.close()
  await Promise.race([app.close(), new Promise(resolve => setTimeout(resolve, 2000))])
  process.exit(process.exitCode ?? 0)
}
