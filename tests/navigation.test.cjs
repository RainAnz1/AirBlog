// Optional browser regression test. Point AIRBLOG_TEST_URL at a running test instance.
// With Playwright available, run: node --test tests/navigation.test.cjs
const test = require('node:test')
const assert = require('node:assert/strict')

const base = process.env.AIRBLOG_TEST_URL
test('archive → articles keeps the lens on the destination during a slow navigation', {
  timeout: 10000,
  skip: !base && 'Set AIRBLOG_TEST_URL to a test instance'
}, async t => {
  const { chromium } = require('playwright')
  const browser = await chromium.launch({ channel: process.env.CHROME_CHANNEL })
  t.after(() => browser.close())
  const page = await browser.newPage()
  const home = new URL('/', base).href
  const archive = home + '?archive=1'
  await page.goto(archive)
  const articles = page.locator('.bar nav a[href="/"]')
  const link = await articles.boundingBox()
  // Hold the response until the outgoing document's animation has finished.
  let record
  const sample = new Promise(resolve => { record = resolve })
  await page.exposeFunction('recordLens', record)
  await page.evaluate(() => {
    document.addEventListener('click', async () => {
      const group = document.querySelector('.bar nav')
      await new Promise(requestAnimationFrame)
      await new Promise(requestAnimationFrame)
      await Promise.allSettled(group.getAnimations({ subtree: true }).map(a => a.finished))
      const lens = getComputedStyle(group, '::before')
      const x = new DOMMatrixReadOnly(lens.transform).m41
      window.recordLens({ url: location.href, distance: Math.abs(x - group.querySelector('a[href="/"]').offsetLeft) })
    }, {once: true})
  })
  const request = page.waitForRequest(home, {timeout: 3000})
  let release
  const gate = new Promise(resolve => { release = resolve })
  await page.route(home, async route => {
    await gate
    await route.continue()
  })
  try {
    await page.mouse.click(link.x + link.width / 2, link.y + link.height / 2)
    await request
    await page.mouse.move(0, 0)
    const result = await sample
    assert.equal(result.url, archive)
    assert.ok(result.distance < 1, 'lens returned to Archive before the response arrived')
  } finally {
    release()
  }
  await page.waitForURL(home)
  assert.equal(await articles.getAttribute('aria-current'), 'page')
  await page.goBack()
  assert.equal(await page.locator('.bar nav [aria-current]').getAttribute('href'), '/?archive=1')
})
