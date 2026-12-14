(() => {
  const form = document.getElementById('editor')
  const content = document.getElementById('markdown')
  const slug = document.getElementById('slug')
  const schedule = document.getElementById('schedule')
  const editButton = document.getElementById('write')
  const previewButton = document.getElementById('preview')
  const result = document.getElementById('rendered')
  const formats = document.querySelector('.format')
  const count = document.getElementById('word-count')
  const title = document.getElementById('title')

  function update() {
    count.textContent = Array.from(content.value.trim()).length.toLocaleString() + ' 字符'
    const inferred = title.value.toLowerCase().replace(/[^\p{L}\p{N}]+/gu, '-').replace(/^-|-$/g, '')
    const path = slug.value.trim().toLowerCase() || Array.from(inferred).slice(0, 100).join('').replace(/-$/, '')
    document.getElementById('slug-hint').textContent = '/posts/' + (path || '…')
  }
  update()
  form.addEventListener('input', update)

  // Keep both keyboard selection and cursor position when wrapping text.
  const syntax = {
    heading: ['## ', '', '标题'], quote: ['> ', '', '引用'], list: ['- ', '', '列表项'],
    bold: ['**', '**', '粗体'], italic: ['*', '*', '斜体'], code: ['`', '`', '代码'],
    link: ['[', '](https://)', '链接文字'], image: ['![', '](https://)', '图片描述']
  }
  formats.addEventListener('click', event => {
    const button = event.target.closest('[data-format]')
    if (!button) return
    const [open, close, placeholder] = syntax[button.dataset.format]
    const start = content.selectionStart
    const end = content.selectionEnd
    const selected = content.value.slice(start, end) || placeholder
    const newLine = !close && start > 0 && content.value[start - 1] !== '\n'
    const prefix = newLine ? '\n' + open : open
    const text = close ? selected : selected.replaceAll('\n', '\n' + open)
    content.focus()
    content.setRangeText(prefix + text + close, start, end, 'end')
    const from = start + prefix.length
    if (close.includes('https://') && start !== end) {
      content.setSelectionRange(from + text.length + 2, from + text.length + 10)
    } else {
      content.setSelectionRange(from, from + text.length)
    }
    content.dispatchEvent(new Event('input', {bubbles: true}))
  })

  function setPreview(show) {
    content.hidden = show
    formats.hidden = show
    result.hidden = !show
    editButton.setAttribute('aria-pressed', !show)
    previewButton.setAttribute('aria-pressed', show)
  }
  let pending
  editButton.addEventListener('click', () => {
    pending?.abort()
    setPreview(false)
    content.focus()
  })
  previewButton.addEventListener('click', async () => {
    pending?.abort()
    setPreview(true)
    result.textContent = '正在预览…'
    const controller = new AbortController()
    pending = controller
    try {
      const response = await fetch('/admin/posts/preview', {
        method: 'POST', body: content.value, signal: controller.signal, redirect: 'error'
      })
      if (!response.ok) throw new Error()
      // Same-origin Goldmark renderer, same HTML policy as a published post.
      const html = await response.json()
      if (controller.signal.aborted) return
      if (html) result.innerHTML = html
      else result.textContent = '输入正文后即可预览。'
    } catch {
      if (!controller.signal.aborted) result.textContent = '预览失败，请检查登录状态、网络和正文大小。编辑内容已保留。'
    }
  })

  function warnBeforeLeaving(event) {
    event.preventDefault()
    event.returnValue = true
  }
  function protectChanges() {
    window.addEventListener('beforeunload', warnBeforeLeaving)
  }
  if ((form.elements.namedItem('id').value === '0' && content.value) || form.querySelector('.error')) {
    protectChanges()
  }
  form.addEventListener('input', protectChanges)
  form.addEventListener('keydown', event => {
    if ((event.ctrlKey || event.metaKey) && event.key.toLowerCase() === 's') {
      event.preventDefault()
      form.requestSubmit(form.querySelector('[value="keep"]'))
    }
  })
  schedule.addEventListener('input', () => schedule.setCustomValidity(''))
  form.addEventListener('submit', event => {
    const action = event.submitter?.value
    if (action === 'schedule' && !schedule.value) {
      event.preventDefault()
      schedule.setCustomValidity('请选择发布时间')
      schedule.reportValidity()
      schedule.setCustomValidity('')
      return
    }
    if (action === 'keep' && schedule.value !== schedule.defaultValue &&
        !confirm('保存不会应用新的定时时间。仍要保存？如需更改时间，请点“确认定时发布”。')) {
      event.preventDefault()
      return
    }
    if (!event.defaultPrevented) window.removeEventListener('beforeunload', warnBeforeLeaving)
  })
})()
