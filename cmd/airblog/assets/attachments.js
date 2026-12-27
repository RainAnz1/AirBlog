(() => {
  const form = document.getElementById('editor')
  const editor = form.querySelector('.editor')
  const fields = form.querySelector('.edit-grid')
  const picker = document.getElementById('attachment-picker')
  const list = document.getElementById('attachment-list')
  const notice = document.getElementById('attachment-alert')
  const limit = Number(document.getElementById('attachments').dataset.limit)
  const endpoint = '/admin/attachments'
  const uploads = new WeakMap()
  let queue = Promise.resolve()

  function alertUser(message) {
    notice.hidden = !message
    notice.textContent = message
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
    delete row.dataset.id
    row.dataset.incomplete = ''
    row.dataset.failed = ''
    row.querySelector('.file-name').removeAttribute('href')
    const status = row.querySelector('small')
    const state = uploads.get(row)
    if (!state) {
      // A server-rendered row has no local File to send again.
      status.textContent = message + '，请移除后重新选择'
      return
    }
    cancelUpload(state.id)
    uploads.set(row, { file: state.file, offset: 0 })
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
    const label = sizeLabel(file.size)
    try {
      if (!state.id) {
        status.textContent = '准备上传…'
        const body = new URLSearchParams({ name: file.name, size: file.size })
        const { id, chunkSize } = await post(endpoint, body, controller)
        if (!id || !Number.isSafeInteger(chunkSize) || chunkSize < 1) throw new Error('无法创建上传')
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
      row.querySelector('.file-name').href = url
      row.querySelector('input').value = state.id
      row.querySelector('input').disabled = false
      row.querySelector('[data-remove]').textContent = '移除'
      progress.hidden = true
      status.textContent = label + ' · 已上传，待保存'
      delete row.dataset.incomplete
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
          : code === 400 ? '文件名或文件大小无效，请移除后重新选择'
          : '服务器拒绝上传，请移除文件并检查上传设置'
        row.querySelector('[data-remove]').textContent = '移除'
        uploads.delete(row)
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

  function addFiles(files) {
    if (!files.length) return
    for (const file of files) {
      const row = document.getElementById('attachment-row').content.firstElementChild.cloneNode(true)
      row.querySelector('.file-name').textContent = file.name
      row.querySelector('progress').setAttribute('aria-label', file.name + ' 上传进度')
      list.append(row)
      if (!file.size || file.size > limit) {
        row.dataset.failed = ''
        row.querySelector('small').textContent = !file.size ? '不能上传空文件' : '文件超过 500 MB，请移除后重新选择'
        row.querySelector('[data-remove]').textContent = '移除'
        continue
      }
      uploads.set(row, { file, offset: 0 })
      enqueue(row)
    }
    form.dispatchEvent(new Event('input', { bubbles: true }))
    list.lastElementChild.scrollIntoView({ block: 'nearest' })
  }

  document.getElementById('add-attachment').addEventListener('click', () => picker.click())
  picker.addEventListener('change', () => {
    addFiles(picker.files)
    picker.value = ''
  })
  // Block the browser from opening dropped files anywhere on the writing page.
  // Text drags still use the browser's native editing behavior.
  function acceptsFiles(target) {
    return editor.contains(target) && !fields.inert
  }
  window.addEventListener('dragover', event => {
    if (!event.dataTransfer.types.includes('Files')) return
    event.preventDefault()
    const active = acceptsFiles(event.target)
    editor.classList.toggle('dragging-files', active)
    if (!active) event.dataTransfer.dropEffect = 'none'
  })
  editor.addEventListener('dragleave', event => {
    if (!editor.contains(event.relatedTarget)) editor.classList.remove('dragging-files')
  })
  window.addEventListener('drop', event => {
    editor.classList.remove('dragging-files')
    if (!event.dataTransfer.files.length && !event.dataTransfer.types.includes('Files')) return
    event.preventDefault()
    if (acceptsFiles(event.target)) addFiles(event.dataTransfer.files)
  })

  list.addEventListener('click', event => {
    const button = event.target.closest('button')
    if (!button) return
    const row = button.closest('li')
    if (button.hasAttribute('data-retry')) return enqueue(row)
    const remove = row.querySelector('[name=remove_file]')
    if (remove) {
      remove.disabled = !remove.disabled
      row.toggleAttribute('data-removed', !remove.disabled)
      button.textContent = remove.disabled ? '移除' : '撤销移除'
    } else {
      uploads.get(row)?.controller?.abort()
      cancelUpload(row.dataset.id)
      row.remove()
    }
    if (!list.querySelector('[data-incomplete]')) alertUser('')
    form.dispatchEvent(new Event('input', { bubbles: true }))
  })

  // Block publish, save and keyboard shortcuts before opening the confirmation dialog.
  window.addEventListener('submit', event => {
    if (event.defaultPrevented || event.target !== form || !list.querySelector('[data-incomplete]')) return
    event.preventDefault()
    event.stopPropagation()
    alertUser('附件尚未传完，请等待上传完成，或重试、移除失败的文件后再保存。')
    notice.scrollIntoView({ block: 'nearest' })
  }, true)
})()
