(() => {
  const form = document.getElementById('editor')
  const editor = form.querySelector('.editor')
  const fields = form.querySelector('.edit-grid')
  const picker = document.getElementById('attachment-picker')
  const imagePicker = document.getElementById('image-picker')
  const content = document.getElementById('markdown')
  const list = document.getElementById('attachment-list')
  const notice = document.getElementById('attachment-alert')
  const limit = Number(document.getElementById('attachments').dataset.limit)
  const imageLimit = Number(document.getElementById('attachments').dataset.imageLimit)
  const endpoint = '/admin/attachments'
  const uploads = new WeakMap()
  let queue = Promise.resolve()

  function alertUser(message) {
    notice.hidden = !message
    notice.textContent = message
  }

  function insertImage(path) {
    if (content.hidden) document.getElementById('write').click()
    const at = content.selectionEnd
    content.focus()
    content.setRangeText('![图片描述](' + path + ')', at, at, 'end')
    content.dispatchEvent(new Event('input', { bubbles: true }))
  }

  function refreshImagePreview(row) {
    if (content.hidden && row.hasAttribute('data-inline') && !list.querySelector('[data-inline][data-incomplete]')) {
      document.getElementById('preview').click()
    }
  }

  // An upload may finish after the author has edited the description, moved
  // the image or deleted it. Only replace surviving references, never a caret.
  function replaceReferences(before, after) {
    const text = content.value
    let i = text.lastIndexOf(before)
    if (i < 0) return
    while (i >= 0) {
      content.setRangeText(after, i, i + before.length, 'preserve')
      if (!i) break
      i = text.lastIndexOf(before, i - 1)
    }
    content.dispatchEvent(new Event('input', { bubbles: true }))
  }

  function sizeLabel(bytes) {
    if (bytes >= 1048576) return (bytes / 1048576).toFixed(1) + ' MB'
    if (bytes >= 1024) return (bytes / 1024).toFixed(1) + ' KB'
    return bytes + ' B'
  }

  async function post(path, body, controller) {
    const timer = setTimeout(() => controller.abort(), 60000)
    try {
      const response = await fetch(path, {
        method: 'POST', body, redirect: 'manual', signal: controller.signal
      })
      const creating = path === endpoint
      if (response.status !== (creating ? 201 : 204)) {
        const error = new Error('上传失败，请检查网络和可用空间后重试')
        error.status = response.type === 'opaqueredirect' ? 401 : response.status
        throw error
      }
      if (creating) return await response.json()
    } finally {
      clearTimeout(timer)
    }
  }

  function cancelUpload(id) {
    // Only unclaimed uploads can be cancelled. They also expire if offline.
    if (id) fetch(endpoint + '/' + id, { method: 'DELETE', redirect: 'error' }).catch(() => {})
  }

  function resetUpload(row, message) {
    const input = row.querySelector('[name=add_file]')
    input.disabled = true
    input.value = ''
    if (uploads.has(row)) delete row.dataset.id
    row.dataset.incomplete = ''
    row.dataset.failed = ''
    row.querySelector('.file-name').removeAttribute('href')
    const insert = row.querySelector('[data-insert]')
    if (insert) insert.hidden = true
    const status = row.querySelector('small')
    const state = uploads.get(row)
    if (!state) {
      // A server-rendered row has no local File to send again.
      status.textContent = message + '，请移除后重新选择'
      return
    }
    cancelUpload(state.id)
    uploads.set(row, { file: state.file, offset: 0, reference: state.reference })
    const progress = row.querySelector('progress')
    progress.value = 0
    progress.hidden = true
    status.textContent = message + '，重试将从头上传'
    row.querySelector('[data-retry]').hidden = false
  }

  form.addEventListener('upload-invalid', event => {
    for (const input of list.querySelectorAll('[name=add_file]')) {
      if (input.disabled || input.value !== event.detail) continue
      const row = input.closest('li')
      resetUpload(row, '保存失败，附件已过期或不可用')
      event.preventDefault()
      requestAnimationFrame(() => row.scrollIntoView({ block: 'center' }))
      break
    }
  })

  async function upload(row) {
    const state = uploads.get(row)
    if (!row.isConnected || !state) return
    const { file } = state
    // Retry with a fresh signal even if the last request timed out.
    const controller = state.controller = new AbortController()
    const status = row.querySelector('small')
    const progress = row.querySelector('progress')
    const inline = row.hasAttribute('data-inline')
    const label = (inline ? '正文图片 · ' : '') + sizeLabel(file.size)
    try {
      if (!state.id) {
        status.textContent = '准备上传…'
        const body = new URLSearchParams({ name: file.name, size: file.size })
        if (inline) body.set('inline', '1')
        const { id, chunkSize } = await post(endpoint, body, controller)
        if (!/^[A-Z2-7]{26,64}$/.test(id) || !Number.isSafeInteger(chunkSize) || chunkSize < 1) throw new Error('无法创建上传')
        if (!row.isConnected) return cancelUpload(id)
        state.id = row.dataset.id = id
        state.chunkSize = chunkSize
      }
      const url = endpoint + '/' + state.id
      progress.hidden = false
      progress.max = file.size
      while (state.offset < file.size) {
        status.textContent = label + ' · 上传中 ' + Math.floor(state.offset * 100 / file.size) + '%'
        const end = Math.min(file.size, state.offset + state.chunkSize)
        await post(url + '?offset=' + state.offset, file.slice(state.offset, end), controller)
        state.offset = progress.value = end
      }
      if (!row.isConnected) return
      if (inline) {
        const path = '/images/' + state.id
        replaceReferences(state.reference, path)
        state.reference = path
        row.querySelector('[data-insert]').hidden = false
      }
      row.querySelector('.file-name').href = url
      row.querySelector('input').value = state.id
      row.querySelector('input').disabled = false
      row.querySelector('[data-remove]').textContent = '移除'
      progress.hidden = true
      status.textContent = label + ' · 已上传，待保存'
      delete row.dataset.incomplete
      refreshImagePreview(row)
      // Keep the File until the post claims it, even if the upload expires first.
      delete state.controller
      if (!list.querySelector('[data-incomplete]')) alertUser('')
    } catch (error) {
      if (!row.isConnected) return
      row.dataset.failed = ''
      const code = error.status
      if (code === 401) {
        const login = document.createElement('a')
        login.href = '/admin/login'
        login.target = '_blank'
        login.rel = 'noopener'
        login.textContent = '在新标签页登录'
        status.textContent = '登录已过期，请'
        status.append(login, '后回到此页重试')
      } else if (state.id && (code === 404 || code === 409)) {
        return resetUpload(row, '上传已过期或进度不一致')
      } else if (state.id && (code === 400 || code === 408)) {
        // Some proxies return 400 for a truncated request. The file name
        // and size were already accepted when this upload was created.
        status.textContent = '分片传输中断，重试可继续上传'
      } else if (code >= 400 && code < 500 && code !== 408 && code !== 429) {
        progress.hidden = true
        status.textContent = code === 413 ? '超过服务器上传限制，请移除文件'
          : code === 415 ? '图片格式不支持，请移除后选择 PNG、JPEG、GIF 或 WebP'
          : code === 400 ? '文件名或文件大小无效，请移除后重新选择'
          : '服务器拒绝上传，请移除文件并检查上传设置'
        row.querySelector('[data-remove]').textContent = '移除'
        return
      } else {
        status.textContent = error.name === 'Error' ? error.message : '网络中断或超时，重试可继续上传'
      }
      row.querySelector('[data-retry]').hidden = false
    }
  }

  function enqueue(row) {
    delete row.dataset.failed
    row.querySelector('[data-retry]').hidden = true
    row.querySelector('small').textContent = '等待上传'
    queue = queue.then(() => upload(row))
  }

  function isImage(file) {
    return /^image\/(jpeg|png|gif|webp)$/i.test(file.type) ||
      (!file.type && /\.(jpe?g|png|gif|webp)$/i.test(file.name))
  }

  function addFiles(files, mode = 'attachment') {
    if (!files.length) return
    const inline = mode === 'image'
    for (const file of files) {
      const row = document.getElementById('attachment-row').content.firstElementChild.cloneNode(true)
      row.querySelector('.file-name').textContent = file.name
      row.querySelector('progress').setAttribute('aria-label', file.name + ' 上传进度')
      list.append(row)
      if (!file.size || file.size > (inline ? imageLimit : limit) || (inline && !isImage(file))) {
        row.dataset.failed = ''
        row.querySelector('small').textContent = !file.size ? '不能上传空文件'
          : inline ? '正文只支持 10 MiB 以内的 PNG、JPEG、GIF 或 WebP。其他文件请用「添加附件」。' : '文件超过 500 MB，请移除后重新选择'
        row.querySelector('[data-remove]').textContent = '移除'
        continue
      }
      const state = { file, offset: 0 }
      if (inline) {
        row.dataset.inline = ''
        const icon = row.querySelector('use')
        icon.setAttribute('href', icon.getAttribute('href').split('#')[0] + '#Image')
        state.reference = 'airblog-upload:' + crypto.getRandomValues(new Uint32Array(3)).join('-')
        insertImage(state.reference)
      }
      uploads.set(row, state)
      enqueue(row)
    }
    form.dispatchEvent(new Event('input', { bubbles: true }))
    if (mode === 'attachment' || list.querySelector('[data-failed]')) list.lastElementChild.scrollIntoView({ block: 'nearest' })
  }

  document.getElementById('add-image').addEventListener('click', () => imagePicker.click())
  imagePicker.addEventListener('change', () => {
    addFiles(imagePicker.files, 'image')
    imagePicker.value = ''
  })
  content.addEventListener('paste', event => {
    const files = event.clipboardData?.files
    if (!files?.length || fields.inert || event.clipboardData.getData('text/plain')) return
    event.preventDefault()
    addFiles(files, 'image')
  })
  document.getElementById('add-attachment').addEventListener('click', () => picker.click())
  picker.addEventListener('change', () => {
    addFiles(picker.files)
    picker.value = ''
  })
  // The drop target, never a failed image type check, selects public downloads.
  // Reject drops outside the marked areas without opening the file in the tab.
  function dropTarget(target) {
    if (fields.inert || !editor.contains(target)) return null
    return target.closest?.('#markdown, #rendered, #add-image, #add-attachment, #attachment-drop')
  }
  let highlighted
  function highlight(target) {
    if (highlighted === target) return
    highlighted?.classList.remove('dragging-files')
    highlighted = target
    highlighted?.classList.add('dragging-files')
  }
  window.addEventListener('dragover', event => {
    if (!event.dataTransfer.types.includes('Files')) return
    event.preventDefault()
    highlight(dropTarget(event.target))
    if (!highlighted) event.dataTransfer.dropEffect = 'none'
  })
  editor.addEventListener('dragleave', event => {
    if (!highlighted?.contains(event.relatedTarget)) highlight(null)
  })
  window.addEventListener('drop', event => {
    highlight(null)
    if (!event.dataTransfer.files.length && !event.dataTransfer.types.includes('Files')) return
    event.preventDefault()
    const target = dropTarget(event.target)
    if (!target) return
    const download = target.matches('#add-attachment, #attachment-drop')
    addFiles(event.dataTransfer.files, download ? 'attachment' : 'image')
  })

  list.addEventListener('click', event => {
    const button = event.target.closest('button')
    if (!button) return
    const row = button.closest('li')
    if (button.hasAttribute('data-retry')) return enqueue(row)
    if (button.hasAttribute('data-insert')) return insertImage('/images/' + row.dataset.id)
    const remove = row.querySelector('[name=remove_file]')
    const state = uploads.get(row)
    if (row.hasAttribute('data-inline') && !row.hasAttribute('data-removed')) {
      const reference = state?.reference || '/images/' + row.dataset.id
      const pending = reference.startsWith('airblog-upload:')
      const placeholder = '![图片描述](' + reference + ')'
      // Only the untouched placeholder is disposable. Preserve edited alt text.
      const remaining = pending ? content.value.replaceAll(placeholder, '') : content.value
      if (remaining.includes(reference)) {
        alertUser('正文仍在使用这张图片。请先在编辑区删除或替换对应的图片链接，再移除文件。')
        return
      }
      if (pending) replaceReferences(placeholder, '')
    }
    if (remove) {
      remove.disabled = !remove.disabled
      row.toggleAttribute('data-removed', !remove.disabled)
      button.textContent = remove.disabled ? '移除' : '撤销移除'
    } else {
      state?.controller?.abort()
      cancelUpload(row.dataset.id)
      row.remove()
    }
    refreshImagePreview(row)
    if (!list.querySelector('[data-incomplete]')) alertUser('')
    form.dispatchEvent(new Event('input', { bubbles: true }))
  })

  // Block publish, save and keyboard shortcuts before opening the confirmation dialog.
  window.addEventListener('submit', event => {
    if (event.defaultPrevented || event.target !== form) return
    let message = ''
    if (list.querySelector('[data-incomplete]')) {
      message = '图片或附件尚未传完，请等待上传完成，或重试、移除失败的文件后再保存。'
    } else if (/airblog-upload:\d+-\d+-\d+/.test(content.value)) {
      message = '正文中还有未完成的图片链接，请删除或重新插入图片。'
    } else if ([...list.querySelectorAll('[data-inline][data-removed]')].some(row => content.value.includes('/images/' + row.dataset.id))) {
      message = '正文仍在引用待移除的图片，请撤销移除或删除对应链接。'
    }
    if (!message) return
    event.preventDefault()
    event.stopPropagation()
    alertUser(message)
    notice.scrollIntoView({ block: 'nearest' })
  }, true)
})()
