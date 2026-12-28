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
let browser
try {
  await app.prepare()
  handle = app.getRequestHandler()
  browser = await chromium.launch({ executablePath: process.env.TALLY_TEST_CHROMIUM || undefined })
  const page = await browser.newPage({ baseURL, serviceWorkers: "block", hasTouch: true, viewport: { width: 390, height: 844 } })
  page.setDefaultTimeout(15000)
  page.on("response", res => {
    const path = new URL(res.url()).pathname
    if (path === "/customers" || path.startsWith("/api/")) console.log(path, res.status())
  })
  page.on("pageerror", error => console.log("page error", error.message.slice(0, 120)))
  const { csrfToken } = await (await page.request.get("/api/auth/csrf")).json()
  const login = await page.request.post("/api/auth/callback/credentials", {
    form: { csrfToken, email: "pilot@tally.test", tenantId: shop, callbackUrl: "/customers" },
    maxRedirects: 0,
  })
  expect(login.status()).toBe(302)
  expect(new URL(login.headers().location, baseURL).pathname).toBe("/customers")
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
  if (process.env.TALLY_TEST_SCREENSHOT) await page.screenshot({ path: process.env.TALLY_TEST_SCREENSHOT })
  await page.getByRole("button", { name: "关闭", exact: true }).tap()
  await expect(panel).toHaveCount(0)
  await page.getByText("云帆商行", { exact: true }).first().click()
  await expect(panel).toBeVisible()
  await expect(panel).not.toContainText("月结30天")
  await page.keyboard.press("Escape")
  await expect(panel).toHaveCount(0)
  const erased = await page.request.post("/api/proxy/ai/customer-memory/forget", {
    data: { customer_id: customer, attribute: "payment_method", confirm: "all_versions" },
  })
  expect(erased.status()).toBe(200)
  await page.getByText("青松商行", { exact: true }).first().click()
  await panel.getByRole("combobox").selectOption("payment_method")
  await panel.getByRole("button", { name: "查询" }).click()
  await expect(panel).toContainText("暂无相关记录")
  await expect(panel).not.toContainText(evidence)
} catch (error) {
  console.error("Browser check failed", error.message)
  process.exitCode = 1
} finally {
  await browser?.close()
  server.close()
  await Promise.race([app.close(), new Promise(resolve => setTimeout(resolve, 2000))])
  process.exit(process.exitCode ?? 0)
}
