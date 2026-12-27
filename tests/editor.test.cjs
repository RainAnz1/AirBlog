// This test writes a post. Use only the disposable loopback instance in CI.
const test = require('node:test')
const assert = require('node:assert/strict')

const base = process.env.AIRBLOG_TEST_URL
const password = process.env.AIRBLOG_TEST_PASSWORD
test('paste, preview, publish and restore an illustrated draft', {
  timeout: 60000,
  skip: !(base && password) && 'Requires a disposable AirBlog instance'
}, async t => {
  assert.equal(new URL(base).hostname, '127.0.0.1')
  const { chromium } = require('playwright')
  const browser = await chromium.launch({ channel: process.env.CHROME_CHANNEL, timeout: 15000 })
  t.after(() => browser.close())
  const page = await browser.newPage({ baseURL: base })
  page.setDefaultTimeout(10000)
  await page.goto('/admin/login')
  await page.locator('#password').fill(password)
  await page.locator('.login-body button[type=submit]').click()
  await page.waitForURL(new URL('/admin/', base).href)
  await page.goto('/admin/posts/new')
  await page.locator('#title').fill('Illustrated draft')
  const body = page.locator('#markdown')
  const rows = page.locator('#attachment-list li')
  async function drop(target, name, type) {
    await target.evaluate((node, { name, type }) => {
      const dataTransfer = new DataTransfer()
      dataTransfer.items.add(new File(['not an image'], name, { type }))
      node.dispatchEvent(new DragEvent('drop', { dataTransfer, bubbles: true, cancelable: true }))
    }, { name, type })
  }
  // An unsupported image dropped into the body must never become a download.
  await drop(body, 'photo.heic', 'image/heic')
  assert.equal(await rows.locator('small').count(), 1)
  assert.match(await rows.locator('small').innerText(), /正文只支持/)
  assert.equal(await body.inputValue(), '')
  await rows.locator('[data-remove]').click()

  // Hold the chunk until the author has continued writing and opened preview.
  let release, uploading
  const gate = new Promise(resolve => { release = resolve })
  const started = new Promise(resolve => { uploading = resolve })
  await page.route(/\/admin\/attachments\/[A-Z2-7]+\?offset=0$/, async route => {
    uploading()
    await gate
    await route.continue()
  }, { times: 1 })
  try {
    await body.evaluate(async textarea => {
      const data = new DataTransfer()
      const canvas = document.createElement('canvas')
      canvas.width = canvas.height = 1
      const blob = await new Promise(resolve => canvas.toBlob(resolve, 'image/png'))
      data.items.add(new File([blob], 'paste.png', { type: 'image/png' }))
      textarea.dispatchEvent(new ClipboardEvent('paste', { clipboardData: data, bubbles: true, cancelable: true }))
    })
    assert.match(await body.inputValue(), /airblog-upload:/)
    await started
    await page.keyboard.insertText(' still writing')
    await page.locator('#preview').click()
    // A drop on preview also uses image validation. Queue it behind the
    // screenshot and let the server reject its misleading file type.
    await drop(page.locator('#rendered'), 'bad.png', 'image/png')
    assert.equal(await page.locator('#attachment-list [data-inline]').count(), 2)
    await page.locator('#preview').click()
  } finally {
    release()
  }
  await page.locator('#attachment-list [data-failed]').waitFor()
  assert.match(await rows.last().locator('small').innerText(), /图片格式不支持/)
  await rows.last().locator('[data-remove]').click()
  await page.waitForFunction(() => document.querySelector('#rendered img')?.naturalWidth === 1)
  const text = await body.inputValue()
  assert.match(text, /^!\[图片描述\]\(\/images\/[A-Z2-7]+\) still writing$/)
  const image = await page.locator('#rendered img').getAttribute('src')
  const publicImage = new URL(image).pathname.replace(/^\/admin/, '')
  assert.equal((await page.request.get(publicImage)).status(), 404)
  await page.locator('button[value=keep]').click()
  await page.waitForURL(/\/admin\/posts\/\d+\?saved=1$/)
  const edit = new URL(page.url()).pathname
  await body.fill('New version')
  await page.locator('#slug').fill('new-version')
  await page.locator('button[value=publish]').click()
  await page.locator('#confirm-action [value=accept]').click()
  await page.locator('#published-link').waitFor()
  const share = await page.locator('[data-permalink]').getAttribute('data-permalink')
  assert.equal(new URL((await page.request.get(share)).url()).pathname, '/posts/new-version')
  assert.equal((await page.request.get(publicImage)).status(), 404)

  await page.goto(edit + '/history')
  await page.locator('.versions li a').click()
  assert.equal(await body.inputValue(), text)
  await page.locator('button[value=keep]').click()
  await page.locator('#confirm-action [value=cancel]').click()
  assert.equal((await page.request.get(publicImage)).status(), 404)
  await page.locator('button[value=keep]').click()
  await page.locator('#confirm-action [value=accept]').click()
  await page.waitForURL(/\/admin\/posts\/\d+\?saved=1$/)
  await page.goto(share)
  assert.equal(new URL(page.url()).pathname, '/posts/illustrated-draft')
  await page.waitForFunction(() => document.querySelector('.reader .prose img')?.naturalWidth === 1)
  assert.equal(await page.locator('.downloads').count(), 0)
})
