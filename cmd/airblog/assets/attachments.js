(() => {
  const form = document.getElementById('editor')
  const editor = form.querySelector('.editor')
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
    const response = await fetch(path, {
      method: 'POST', body, redirect: 'manual',
      signal: AbortSignal.any([controller.signal, AbortSignal.timeout(60000)])
    })
    if (response.type === 'opaqueredirect') throw new Error('登录已过期，请在另一个标签页登录后重试')
    if (response.status === 413) throw new Error('上传超过大小限制')
    if (response.status === 400) throw new Error('请检查文件名和文件大小')
    if (response.status === 404) throw new Error('上传已过期，请移除后重新选择文件')
    if (!response.ok) throw new Error('上传失败，请检查网络和可用空间后重试')
    return response
  }

  async function upload(row) {
    const state = uploads.get(row)
    if (!row.isConnected) return
    const { file, controller } = state
    const status = row.querySelector('small')
    const progress = row.querySelector('progress')
    const label = sizeLabel(file.size)
    try {
      if (!state.id) {
        status.textContent = '准备上传…'
        const body = new URLSearchParams({ name: file.name, size: file.size })
        const response = await post(endpoint, body, controller)
        const { id, chunkSize } = await response.json()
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
      uploads.delete(row)
      if (!list.querySelector('[data-incomplete]')) alertUser('')
    } catch (error) {
      if (controller.signal.aborted) return
      row.dataset.failed = ''
      status.textContent = error.name === 'Error' ? error.message : '网络中断，重试可从上个分片继续'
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
      uploads.set(row, { file, offset: 0, controller: new AbortController() })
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
  editor.addEventListener('dragover', event => {
    if (!event.dataTransfer.types.includes('Files')) return
    event.preventDefault()
    editor.classList.add('dragging-files')
  })
  editor.addEventListener('dragleave', event => {
    if (!editor.contains(event.relatedTarget)) editor.classList.remove('dragging-files')
  })
  editor.addEventListener('drop', event => {
    editor.classList.remove('dragging-files')
    if (!event.dataTransfer.files.length) return
    event.preventDefault()
    addFiles(event.dataTransfer.files)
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
      uploads.get(row)?.controller.abort()
      if (row.dataset.id) {
        // Unclaimed uploads also expire automatically if the network is down.
        fetch(endpoint + '/' + row.dataset.id, { method: 'DELETE', redirect: 'error' }).catch(() => {})
      }
      row.remove()
    }
    if (!list.querySelector('[data-incomplete]')) alertUser('')
    form.dispatchEvent(new Event('input', { bubbles: true }))
  })

  // Block publish, save and keyboard shortcuts before opening the confirmation dialog.
  window.addEventListener('submit', event => {
    if (event.target !== form || !list.querySelector('[data-incomplete]')) return
    event.preventDefault()
    event.stopPropagation()
    alertUser('附件尚未传完，请等待上传完成，或重试、移除失败的文件后再保存。')
    notice.scrollIntoView({ block: 'nearest' })
  }, true)
})()
