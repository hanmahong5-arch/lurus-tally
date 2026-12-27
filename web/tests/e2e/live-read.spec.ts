import { expect, test, type Page } from "@playwright/test"

test("product views reconcile on reconnect and focus without losing search", async ({ page, browser }) => {
  const mobile = await browser.newContext({
    storageState: await page.context().storageState(),
    viewport: { width: 390, height: 844 },
    isMobile: true,
    hasTouch: true,
  })
  let items = [{ id: "p1", name: "Sync Alpha", code: "A", enabled: true }]
  async function openProducts(view: Page) {
    await view.route("**/api/proxy/**", async route => {
      const req = route.request()
      const url = new URL(req.url())
      if (url.pathname === "/api/proxy/products/p1" && req.method() === "DELETE") {
        items = []
        return route.fulfill({ status: 204 })
      }
      const rows = url.pathname === "/api/proxy/products" ? items : []
      await route.fulfill({ json: { items: rows, total: rows.length } })
    })
    await view.goto("/products")
    await expect(view.getByText("Sync Alpha", { exact: true }).first()).toBeVisible()
  }

  try {
    const phone = await mobile.newPage()
    const sibling = await page.context().newPage()
    await openProducts(sibling)
    await openProducts(page)
    await openProducts(phone)
    const search = phone.getByPlaceholder(/搜索商品名称/)
    const filtered = phone.waitForResponse(r => new URL(r.url()).searchParams.get("q") === "Sync")
    await search.fill("Sync")
    await search.press("Enter")
    await filtered
    await mobile.setOffline(true)
    items = [{ ...items[0], name: "Sync Beta" }]
    await page.evaluate(() => window.dispatchEvent(new Event("focus")))
    await expect(page.getByText("Sync Beta", { exact: true }).first()).toBeVisible()
    await expect(phone.getByText("Sync Alpha", { exact: true }).first()).toBeVisible()
    await mobile.setOffline(false)
    await expect(phone.getByText("Sync Beta", { exact: true }).first()).toBeVisible()
    await expect(search).toHaveValue("Sync")

    await sibling.getByRole("button", { name: "删除", exact: true }).first().click()
    await expect.poll(() => items.length).toBe(0)
    await expect(page.getByText("Sync Beta", { exact: true })).toHaveCount(0, { timeout: 5000 })
  } finally {
    await mobile.close()
  }
})
