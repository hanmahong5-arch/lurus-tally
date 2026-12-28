// Launched by TestCustomerReviewBrowser with a disposable local Tally backend.
import { createServer } from "node:http"
import { once } from "node:events"
import next from "next"
import { chromium, expect } from "@playwright/test"

const [shop, customer, evidence] = process.argv.slice(2)
if (!process.env.BACKEND_URL?.startsWith("http://127.0.0.1:") || !evidence) throw Error("local test fixture required")
let handle
const server = createServer((req, res) => handle(req, res))
server.listen(0, "127.0.0.1")
await once(server, "listening")
const port = server.address().port
const baseURL = "http://127.0.0.1:" + port
process.env.AUTH_URL = baseURL
// Auth.js validates all configured providers, even during offline dev sign-in.
process.env.OIDC_ISSUER = process.env.BACKEND_URL
process.env.OIDC_CLIENT_ID = "local-fixture"
const app = next({ dev: true, hostname: "127.0.0.1", port })
let browser, page
try {
  await app.prepare()
  handle = app.getRequestHandler()
  browser = await chromium.launch({ executablePath: process.env.TALLY_TEST_CHROMIUM || undefined })
  page = await browser.newPage({ baseURL, serviceWorkers: "block", hasTouch: true, viewport: { width: 390, height: 844 } })
  page.setDefaultTimeout(20000)
  page.on("requestfailed", req => console.log("request failed", new URL(req.url()).pathname, req.failure()?.errorText))
  page.on("response", res => {
    const path = new URL(res.url()).pathname
    if (path === "/customers" || path.startsWith("/api/")) console.log(path, res.status())
  })
  page.on("console", msg => console.log("console", msg.type(), msg.location().lineNumber))
  page.on("pageerror", error => console.log("page error", error.message.slice(0, 120)))
  const { csrfToken } = await (await page.request.get("/api/auth/csrf")).json()
  const login = await page.request.post("/api/auth/callback/credentials", {
    form: { csrfToken, email: "pilot@tally.test", tenantId: shop, callbackUrl: "/customers" },
    maxRedirects: 0,
  })
  expect(login.status()).toBe(302)
  expect(new URL(login.headers().location, baseURL).pathname).toBe("/customers")
  // Compile the development route before navigation. Next writes the runtime
  // and page chunks on demand; a production deployment has these at startup.
  const compiled = await page.request.get("/customers", { timeout: 60000, maxRedirects: 0 })
  expect(compiled.status()).toBe(200)
  await compiled.dispose()
  await page.goto("/customers", { timeout: 60000 })
  console.log("loaded", new URL(page.url()).pathname)
  await page.getByText("青松商行", { exact: true }).first().click()
  const panel = page.getByRole("region", { name: "客户记忆" })
  await panel.getByRole("combobox").selectOption("payment_method")
  const call = page.waitForResponse(r => r.url().endsWith("/customer-memory/evidence"))
  await panel.getByRole("button", { name: "查询" }).click()
  const res = await call
  expect(res.status()).toBe(200)
  expect(res.headers()["cache-control"]).toContain("no-store")
  await expect(panel).toContainText("月结30天")
  await expect(panel).toContainText(evidence)
  const sourceButton = panel.getByRole("button", { name: "查看来源" })
  const read = page.waitForResponse(r => r.url().endsWith("/customer-memory/source"))
  await sourceButton.tap()
  const source = await read
  expect(source.status()).toBe(200)
  expect(source.headers()["cache-control"]).toContain("no-store")
  await expect(panel.locator("blockquote")).toHaveText("青松商行约定月结30天 📆")
  await expect(panel.locator("mark")).toHaveText("月结30天")
  await expect(panel.locator("time")).toBeVisible()
  if (process.env.TALLY_TEST_SCREENSHOT) await page.screenshot({ path: process.env.TALLY_TEST_SCREENSHOT })
  await page.getByRole("button", { name: "关闭", exact: true }).tap()
  await expect(panel).toHaveCount(0)
  await page.getByText("云帆商行", { exact: true }).first().click()
  await expect(panel).toBeVisible()
  await expect(panel).not.toContainText("月结30天")
  await page.keyboard.press("Escape")
  await expect(panel).toHaveCount(0)
  await page.getByText("青松商行", { exact: true }).first().click()
  await panel.getByRole("combobox").selectOption("payment_method")
  await panel.getByRole("button", { name: "查询" }).click()
  await expect(sourceButton).toBeVisible()
  // Another client erases the fact between viewing a receipt and opening it.
  const erased = await page.request.post("/api/proxy/ai/customer-memory/forget", {
    data: { customer_id: customer, attribute: "payment_method", confirm: "all_versions" },
  })
  expect(erased.status()).toBe(200)
  await sourceButton.tap()
  await expect(panel).toContainText("记录已变更或失效")
  await expect(panel).not.toContainText(evidence)
  await expect(panel).not.toContainText("月结30天")
  await panel.getByRole("button", { name: "重新查询" }).tap()
  await expect(panel).toContainText("暂无相关记录")
  await expect(panel).not.toContainText(evidence)
} catch (error) {
  if (page && process.env.TALLY_TEST_SCREENSHOT) {
    console.log("hydration", await page.evaluate(() => ({
      ready: document.readyState,
      scripts: Array.from(document.scripts).filter(s => s.src).map(s => new URL(s.src).pathname),
      resources: performance.getEntriesByType("resource").filter(r => r.name.includes("/chunks/")).map(r => [new URL(r.name).pathname, r.transferSize]),
    })).catch(() => "page unavailable"))
    await page.screenshot({ path: process.env.TALLY_TEST_SCREENSHOT + ".failure.png", timeout: 3000 }).catch(() => {})
  }
  console.error("Browser check failed", error.message)
  process.exitCode = 1
} finally {
  await browser?.close()
  server.close()
  await Promise.race([app.close(), new Promise(resolve => setTimeout(resolve, 2000))])
  process.exit(process.exitCode ?? 0)
}
