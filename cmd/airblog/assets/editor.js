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
  const slugWarning = document.getElementById('slug-warning')

  function articleSlug() {
    const inferred = title.value.toLowerCase().replace(/[^\p{L}\p{N}]+/gu, '-').replace(/^-|-$/g, '')
    return slug.value.trim().toLowerCase() || Array.from(inferred).slice(0, 100).join('').replace(/-$/, '')
  }
  function updatePath() {
    const path = articleSlug()
    document.getElementById('slug-hint').textContent = '/posts/' + (path || '…')
    if (slugWarning) slugWarning.hidden = path === slugWarning.dataset.current
  }
  updatePath()
  title.addEventListener('input', updatePath)
  slug.addEventListener('input', updatePath)

  const bodyLimit = Number(content.dataset.limit)
  let countTimer
  function exceedsLimit() {
    // A UTF-16 code unit needs at most three bytes in UTF-8.
    return content.value.length > bodyLimit / 3 && new Blob([content.value]).size > bodyLimit
  }
  function updateCount() {
    const over = exceedsLimit()
    count.classList.toggle('danger', over)
    count.textContent = over ? '正文已超过 512 KiB' : Array.from(content.value.trim()).length.toLocaleString() + ' 字符'
  }
  updateCount()
  content.addEventListener('input', () => {
    clearTimeout(countTimer)
    countTimer = setTimeout(updateCount, 200)
  })

  // Keep both keyboard selection and cursor position when wrapping text.
  const syntax = {
    heading: ['## ', '', '标题'], quote: ['> ', '', '引用'], list: ['- ', '', '列表项'],
    bold: ['**', '**', '粗体'], italic: ['*', '*', '斜体'], code: ['`', '`', '代码'],
    link: ['[', '](https://)', '链接文字'], image: ['![', '](https://)', '图片描述']
  }
  function formatLines(prefix, placeholder, start, end) {
    // A selection ending with a newline belongs to the preceding line.
    const value = content.value
    const from = value.slice(0, start).lastIndexOf('\n') + 1
    const last = end > start && value[end - 1] === '\n' ? end - 1 : end
    const newline = value.indexOf('\n', last)
    const to = newline === -1 ? value.length : newline
    if (from === to) {
      content.setRangeText(prefix + placeholder, from, to, 'end')
      content.setSelectionRange(from + prefix.length, from + prefix.length + placeholder.length)
      return
    }
    const lines = value.slice(from, to).split('\n')
    const remove = lines.every(line => !line || line.startsWith(prefix))
    const block = lines.map(line => {
      if (!line) return ''
      if (remove) return line.slice(prefix.length)
      return line.startsWith(prefix) ? line : prefix + line
    }).join('\n')
    content.setRangeText(block, from, to, 'select')
    if (start === end) {
      const caret = Math.max(from, start + block.length - (to - from))
      content.setSelectionRange(caret, caret)
    }
  }

  function applyFormat(format) {
    const [open, close, placeholder] = syntax[format]
    const start = content.selectionStart
    const end = content.selectionEnd
    content.focus()
    if (!close) {
      formatLines(open, placeholder, start, end)
    } else {
      const text = content.value.slice(start, end) || placeholder
      content.setRangeText(open + text + close, start, end, 'end')
      const from = start + open.length
      if (close.includes('https://') && start !== end) {
        content.setSelectionRange(from + text.length + 2, from + text.length + 10)
      } else {
        content.setSelectionRange(from, from + text.length)
      }
    }
    content.dispatchEvent(new Event('input', {bubbles: true}))
  }
  formats.addEventListener('click', event => {
    const button = event.target.closest('[data-format]')
    if (button) applyFormat(button.dataset.format)
  })
  content.addEventListener('keydown', event => {
    if (event.isComposing || event.altKey || event.shiftKey || !(event.metaKey || event.ctrlKey)) return
    const format = { b: 'bold', i: 'italic', k: 'link' }[event.key.toLowerCase()]
    if (!format) return
    event.preventDefault()
    if (!event.repeat) applyFormat(format)
  })

  function setPreview(show) {
    content.hidden = show
    formats.hidden = show
    result.hidden = !show
    editButton.setAttribute('aria-pressed', !show)
    previewButton.setAttribute('aria-pressed', show)
  }

  function showPreview(html) {
    // Resolve relative paths before the browser starts fetching images.
    // Preview and published pages live in different directories.
    const template = document.createElement('template')
    template.innerHTML = html
    const path = articleSlug()
    const base = new URL('/posts/' + (/^[\p{L}\p{N}-]+$/u.test(path) ? path : 'draft'), location.origin)
    for (const node of template.content.querySelectorAll('a[href], img[src]')) {
      const link = node.tagName === 'A'
      const attr = link ? 'href' : 'src'
      const value = node.getAttribute(attr).trim()
      if (link && value.startsWith('#')) continue
      node.removeAttribute(attr)
      if (!value) continue
      let url
      try { url = new URL(value, base) } catch { continue }
      if (!['https:', 'http:'].includes(url.protocol) && !(link && ['mailto:', 'tel:'].includes(url.protocol))) continue
      // A draft or pending image needs the admin cookie. Never put that
      // private preview route in Markdown or rewrite an external image.
      if (!link && value.startsWith('/images/') && url.origin === location.origin) {
        const image = url.pathname.match(/^\/images\/([A-Z2-7]{26,64})$/)
        if (image && form.querySelector('[data-inline][data-id="' + image[1] + '"]:not([data-removed])')) {
          url.pathname = '/admin' + url.pathname
        }
      }
      node.setAttribute(attr, url.href)
      if (link) {
        node.target = '_blank'
        node.rel = 'noopener noreferrer'
      }
    }
    result.replaceChildren(template.content)
  }

  result.addEventListener('click', event => {
    const link = event.target.closest('a[href^="#"]')
    if (!link) return
    event.preventDefault()
    let id
    try { id = decodeURIComponent(link.hash.slice(1)) } catch { return }
    const target = document.getElementById(id)
    if (target && result.contains(target)) target.scrollIntoView({ block: 'nearest' })
  })

  let pending
  function resumeWriting() {
    pending?.abort()
    setPreview(false)
    content.focus()
  }
  editButton.addEventListener('click', resumeWriting)
  // Enter in a single-line field would implicitly save a public article.
  form.addEventListener('keydown', event => {
    if (event.key !== 'Enter' || event.isComposing || event.keyCode === 229) return
    if (event.target !== title && event.target !== slug) return
    event.preventDefault()
    if (event.target === title) resumeWriting()
  })
  previewButton.addEventListener('click', async () => {
    pending?.abort()
    const active = content.hidden ? result : content
    const progress = active.scrollTop / Math.max(1, active.scrollHeight - active.clientHeight)
    setPreview(true)
    if (exceedsLimit()) {
      result.textContent = '正文已超过 512 KiB，请精简后再预览。'
      return
    }
    result.textContent = '正在预览…'
    const controller = new AbortController()
    pending = controller
    try {
      const response = await fetch('/admin/posts/preview', {
        method: 'POST', body: content.value, signal: controller.signal, redirect: 'manual'
      })
      if (controller.signal.aborted) return
      if (response.type === 'opaqueredirect' || response.status === 401) {
        result.textContent = '登录已过期，重新登录后可继续预览。'
        const login = document.createElement('a')
        login.href = '/admin/login'
        login.target = '_blank'
        login.rel = 'noopener'
        login.textContent = '在新标签页登录'
        result.append(login)
        return
      }
      if (!response.ok) throw new Error()
      // Same-origin Goldmark renderer, same HTML policy as a published post.
      const html = await response.json()
      if (controller.signal.aborted) return
      if (html) showPreview(html)
      else result.textContent = '输入正文后即可预览。'
      result.scrollTop = progress * (result.scrollHeight - result.clientHeight)
    } catch {
      if (!controller.signal.aborted) result.textContent = '预览失败，请检查登录状态、网络和正文大小。编辑内容已保留。'
    }
  })

  const keep = form.querySelector('[value="keep"]')
  const keepLabel = keep.textContent.trim()
  const fields = form.querySelector('.edit-grid')
  const feedback = form.querySelector('.feedback:not(#save-error)')
  const saveError = document.getElementById('save-error')
  const savePending = document.getElementById('save-pending')
  const publishedLink = document.getElementById('published-link')
  const wasScheduled = form.elements.namedItem('check_scheduled') !== null
  let saving = false
  let editedDuringSave = false
  let saveAgain = false
  let savedTimer

  function warnBeforeLeaving(event) {
    event.preventDefault()
    event.returnValue = true
  }
  function protectChanges() {
    window.addEventListener('beforeunload', warnBeforeLeaving)
  }
  if ((form.elements.namedItem('id').value === '0' && (content.value || title.value)) || feedback?.classList.contains('error')) {
    protectChanges()
  }
  form.addEventListener('input', () => {
    protectChanges()
    if (saving) {
      editedDuringSave = true
      // Never publish text typed after the last explicit shortcut.
      saveAgain = false
    } else if (savedTimer) clearSavedLabel()
    if (feedback) feedback.hidden = true
  })
  document.addEventListener('keydown', event => {
    if (event.isComposing || event.keyCode === 229 || event.shiftKey || event.altKey) return
    if ((event.ctrlKey || event.metaKey) && event.key.toLowerCase() === 's') {
      event.preventDefault()
      if (event.repeat || document.querySelector('dialog[open]')) return
      if (!saving) form.requestSubmit(keep)
      else if (editedDuringSave && !fields.inert) saveAgain = true
    }
  })

  // Offer a local copy only on demand. Never persist private drafts in browser storage.
  function exportMarkdown() {
    const metadata = '---\nairblog_draft: true\ntitle: ' + JSON.stringify(title.value) + '\nslug: ' + JSON.stringify(slug.value) + '\n---\n'
    const link = document.createElement('a')
    link.href = URL.createObjectURL(new Blob([metadata, content.value], { type: 'text/markdown;charset=utf-8' }))
    const filename = articleSlug().replace(/[^\p{L}\p{N}-]+/gu, '-')
    link.download = (Array.from(filename).slice(0, 60).join('') || 'airblog-draft') + '.md'
    link.click()
    setTimeout(() => URL.revokeObjectURL(link.href), 1000)
  }
  for (const button of form.querySelectorAll('[data-export-markdown]')) {
    button.addEventListener('click', exportMarkdown)
  }

  function showSaveError(message, reason, trashURL) {
    saveError.querySelector('span').textContent = message
    document.getElementById('save-login').hidden = reason !== 'login'
    const trash = document.getElementById('save-trash')
    trash.hidden = !trashURL
    if (trashURL) trash.href = trashURL
    document.getElementById('save-latest').hidden = reason !== 'conflict' && reason !== 'uncertain'
    saveError.hidden = false
    saveError.scrollIntoView({ block: 'nearest' })
  }

  function uncertainSave() {
    showSaveError('未收到保存确认，文稿仍在本页。请先在新标签页核对文章，再决定是否重试。', 'uncertain')
  }

  function clearSavedLabel() {
    clearTimeout(savedTimer)
    savedTimer = null
    keep.textContent = keepLabel
  }

  function setSaving(busy, lockForm = false) {
    saving = busy
    fields.inert = lockForm
    form.setAttribute('aria-busy', String(busy))
    for (const button of form.querySelectorAll('[type=submit]')) button.disabled = busy
    keep.textContent = busy ? '保存中…' : keepLabel
  }

  async function requestSave(body) {
    const response = await fetch(form.action, {
      method: 'POST', body, headers: { Accept: 'application/json' },
      redirect: 'manual', signal: AbortSignal.timeout?.(30000)
    })
    if (response.type === 'opaqueredirect' || response.status === 401) {
      return showSaveError('登录已过期。请重新登录后回到此页保存。', 'login')
    }
    if (response.status === 413) return showSaveError('请求过大。请检查正文大小和服务器上传限制。')
    if (response.status === 409 || response.status === 422) {
      const problem = await response.json()
      if (problem.conflict) return showSaveError('文章已有新版本。请对照最新版本合并修改，再从新标签页保存。', 'conflict')
      // The server rolled back this request. Never retry a changed snapshot.
      if (problem.wentLive && body.has('check_scheduled')) {
        const message = body.get('publication') === 'schedule'
          ? '文章已按原计划发布。重新定时将暂时下架文章和附件，是否继续？'
          : '文章已按原计划发布。保存后读者会立即看到修改，是否继续？'
        if (editedDuringSave || !confirm(message)) {
          return showSaveError('文章已按原计划发布，本次修改尚未保存。请核对内容后再提交。')
        }
        fields.inert = true
        body.delete('check_scheduled')
        return requestSave(body)
      }
      if (problem.uploadID && !form.dispatchEvent(new CustomEvent('upload-invalid', {
        detail: problem.uploadID, cancelable: true
      }))) return
      return showSaveError(problem.error, 'validation', problem.trashURL)
    }
    if (response.status >= 500) return uncertainSave()
    if (!response.ok) return showSaveError('保存失败，编辑内容仍在本页。请稍后重试。')
    const saved = await response.json()
    if (!saved.id || !saved.revision) throw new Error()
    return saved
  }

  // Catch oversized drafts before the document-level publication dialog.
  window.addEventListener('submit', event => {
    if (event.target !== form || !exceedsLimit()) return
    event.preventDefault()
    event.stopPropagation()
    showSaveError('正文已超过 512 KiB，请精简后再保存。')
  }, true)

  form.addEventListener('submit', async event => {
    // The confirmation dialog and unfinished uploads can veto this submission.
    if (event.defaultPrevented) return
    event.preventDefault()
    if (saving) return
    // On a public post, "keep" immediately publishes the submitted edits.
    // Only send an action that came from an explicit publication control.
    const button = event.submitter
    if (!button || button.form !== form || button.name !== 'publication' ||
        !['keep', 'draft', 'publish', 'schedule'].includes(button.value)) {
      showSaveError('无法识别保存操作，修改未提交。请使用对应的保存或发布按钮，或下载当前文稿。')
      return
    }
    const action = button.value
    if (action === 'schedule' && !schedule.value) {
      schedule.setCustomValidity('请选择发布时间')
      schedule.reportValidity()
      schedule.setCustomValidity('')
      return
    }
    if (action === 'keep' && schedule.value !== schedule.defaultValue) {
      const effect = publishedLink ? '修改会立即公开' : '文章会保留当前发布状态'
      if (!confirm('保存将放弃新选的时间，' + effect + '。仍要保存吗？如需改期，请点“确认定时发布”。')) return
    }
    const body = new URLSearchParams(new FormData(form))
    body.set('publication', action)
    // Ordinary edits keep the caret, undo history and any typing during the request.
    // New posts, file changes and publication controls need a fresh server view.
    const stay = action === 'keep' && !form.querySelector('.version-notice') &&
      body.get('id') !== '0' && schedule.value === schedule.defaultValue &&
      !body.has('add_file') && !body.has('remove_file')
    editedDuringSave = false
    saveAgain = false
    clearSavedLabel()
    if (feedback) feedback.hidden = true
    saveError.hidden = true
    setSaving(true, !stay)
    let navigating = false
    try {
      const saved = await requestSave(body)
      if (!saved) return
      if (!editedDuringSave) window.removeEventListener('beforeunload', warnBeforeLeaving)
      if (!stay || (wasScheduled && saved.status === 'published' && !editedDuringSave)) {
        fields.inert = true
        const editURL = saved.editURL || '/admin/posts/' + saved.id + '?saved=1'
        location.replace(editURL)
        navigating = true
        keep.textContent = '已保存'
        // If the GET is slow or cancelled, offer a fresh GET rather than
        // unlocking a form whose IDs, revision or attachments are stale.
        setTimeout(() => {
          const reopen = document.createElement('a')
          reopen.className = keep.className
          reopen.href = editURL
          reopen.textContent = '继续编辑'
          reopen.title = '文章已保存，重新打开编辑器'
          keep.replaceWith(reopen)
          form.removeAttribute('aria-busy')
        }, 1500)
        return
      }
      form.elements.namedItem('revision').value = saved.revision
      const sameTitle = title.value === body.get('title')
      if (sameTitle && title.value !== saved.title) title.value = saved.title
      // An empty slug is derived from the current title. Do not pin the
      // previous title's slug while another edit is waiting to be saved.
      if (slug.value === body.get('slug') && (sameTitle || slug.value.trim()) && slug.value !== saved.slug) {
        slug.value = saved.slug
      }
      if (publishedLink) publishedLink.href = '/posts/' + saved.slug
      if (slugWarning) slugWarning.dataset.current = saved.slug
      updatePath()
      savePending.hidden = !editedDuringSave
      if (!editedDuringSave) savedTimer = setTimeout(clearSavedLabel, 1800)
      else if (saveAgain) queueMicrotask(() => form.requestSubmit(keep))
    } catch {
      uncertainSave()
    } finally {
      // A slow redirect must not re-enable the old revision in the meantime.
      if (!navigating) setSaving(false)
      if (savedTimer) keep.textContent = '已保存'
      else if (!navigating && !savePending.hidden) keep.textContent = '再次保存'
    }
  })
})()
