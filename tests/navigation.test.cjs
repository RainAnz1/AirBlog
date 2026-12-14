// Optional browser regression test. Point AIRBLOG_TEST_URL at a running test instance.
// With Playwright available, run: node --test tests/navigation.test.cjs
const test = require('node:test')
const assert = require('node:assert/strict')

const base = process.env.AIRBLOG_TEST_URL
test('archive → articles keeps the lens on the destination during a slow navigation', {
  timeout: 60000,
  skip: !base && 'Set AIRBLOG_TEST_URL to a test instance'
}, async t => {
  const { chromium } = require('playwright')
  const browser = await chromium.launch({ channel: process.env.CHROME_CHANNEL, timeout: 15000 })
  t.after(() => browser.close())
  const page = await browser.newPage()
  page.setDefaultTimeout(10000)
  const home = new URL('/', base).href
  const archive = home + '?archive=1'
  const navigation = { waitUntil: 'domcontentloaded' }
  await page.goto(archive, navigation)
  const articles = page.locator('.bar nav.ready a[href="/"]')
  const link = await articles.boundingBox()
  // Hold the response until the outgoing document's animation has finished.
  let record
  const sample = new Promise(resolve => { record = resolve })
  await page.exposeFunction('recordLens', record)
  await page.evaluate(() => {
    const group = document.querySelector('.bar nav')
    // Sample after the pointer leaves while the response is still held.
    group.addEventListener('pointerleave', async () => {
      await new Promise(requestAnimationFrame)
      await new Promise(requestAnimationFrame)
      await Promise.allSettled(group.getAnimations({ subtree: true }).map(a => a.finished))
      const lens = getComputedStyle(group, '::before')
      const x = new DOMMatrixReadOnly(lens.transform).m41
      window.recordLens({ url: location.href, distance: Math.abs(x - group.querySelector('a[href="/"]').offsetLeft) })
    }, {once: true})
  })
  let release
  const gate = new Promise(resolve => { release = resolve })
  await page.route(home, async route => {
    await gate
    await route.continue()
  }, { times: 1 })
  let timer
  try {
    await Promise.all([
      page.waitForRequest(home),
      page.mouse.click(link.x + link.width / 2, link.y + link.height / 2)
    ])
    await page.mouse.move(0, 0)
    const result = await Promise.race([
      sample,
      new Promise((_, reject) => {
        timer = setTimeout(() => reject(new Error('No lens reading after pointerleave during pending navigation')), 10000)
      })
    ])
    assert.equal(result.url, archive)
    assert.ok(result.distance < 1, 'lens returned to Archive before the response arrived')
  } finally {
    clearTimeout(timer)
    release()
  }
  await page.waitForURL(home, navigation)
  assert.equal(await articles.getAttribute('aria-current'), 'page')
  await page.goBack(navigation)
  assert.equal(await page.locator('.bar nav [aria-current]').getAttribute('href'), '/?archive=1')
})
