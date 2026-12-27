(() => {
  // Keep the user's filters, but never replay a trash receipt from history.
  const url = new URL(location.href)
  if (url.searchParams.has('notice')) {
    url.searchParams.delete('notice')
    history.replaceState(history.state, '', url)
    window.addEventListener('pageshow', event => {
      if (event.persisted) document.querySelector('.feedback[role=status]')?.remove()
    })
  }

  // Closing a permanent-delete prompt also discards the typed confirmation.
  for (const prompt of document.querySelectorAll('.purge')) {
    prompt.addEventListener('toggle', event => {
      if (event.newState === 'closed') prompt.querySelector('form').reset()
    })
  }

  const drop = document.querySelector('.file-drop')
  if (drop) {
    const file = drop.querySelector('input')
    drop.addEventListener('dragover', event => {
      event.preventDefault()
      drop.classList.add('dragging')
    })
    drop.addEventListener('dragleave', () => drop.classList.remove('dragging'))
    drop.addEventListener('drop', event => {
      event.preventDefault()
      drop.classList.remove('dragging')
      if (event.dataTransfer.files.length === 1) file.files = event.dataTransfer.files
      else file.value = ''
      file.dispatchEvent(new Event('change'))
    })
    file.addEventListener('change', () => {
      const item = file.files[0]
      const valid = item && /\.m(d|arkdown)$/i.test(item.name) && item.size > 0 && item.size <= Number(file.dataset.limit)
      file.setCustomValidity(valid ? '' : '请选择一个非空的 .md 或 .markdown 文件，正文最多 512 KiB，含元数据最多 516 KiB。')
      if (!valid) file.reportValidity()
    })
  }

  const endpoint = document.getElementById('endpoint')
  if (endpoint) endpoint.value = new URL(endpoint.value, location.origin).href

  // Keep the history entry a GET. Refreshing a token receipt must not
  // submit another creation request or persist a secret in browser storage.
  const issue = document.getElementById('issue-agent')
  if (issue) {
    const submit = issue.querySelector('button')
    const error = document.getElementById('agent-error')
    issue.addEventListener('submit', async event => {
      if (event.defaultPrevented) return
      event.preventDefault()
      if (submit.disabled) return
      const body = new URLSearchParams(new FormData(issue))
      const currentList = document.getElementById('agent-list')
      submit.disabled = true
      issue.inert = true
      currentList.inert = true
      document.querySelector('.feedback[role=status]')?.remove()
      error.hidden = true
      try {
        const response = await fetch(issue.action, {
          method: 'POST', body, redirect: 'manual', signal: AbortSignal.timeout?.(30000)
        })
        if (response.type === 'opaqueredirect') {
          location.replace('/admin/agents')
          return
        }
        const page = new DOMParser().parseFromString(await response.text(), 'text/html')
        if (response.status === 422) {
          error.textContent = page.querySelector('.feedback[role=alert]:not([hidden])')?.textContent || '请检查名称和权限。'
          error.hidden = false
          return
        }
        const panel = page.querySelector('.token-panel')
        const list = page.getElementById('agent-list')
        if (response.status !== 201 || !panel || !list) throw new Error()
        document.querySelector('.token-panel')?.remove()
        currentList.replaceWith(list)
        issue.closest('.agent-create').before(panel)
        issue.reset()
        panel.querySelector('button').focus()
      } catch {
        error.textContent = '未收到签发确认。请先刷新列表，检查是否已有新令牌，再决定是否重新创建。'
        error.hidden = false
      } finally {
        submit.disabled = false
        issue.inert = false
        currentList.inert = false
        if (!error.hidden && document.querySelector('.token-panel')) {
          error.textContent += ' 下方仍是上一次签发的令牌。'
        }
      }
    })
    window.addEventListener('pagehide', () => document.querySelector('.token-panel')?.remove())
  }

  const dialog = document.getElementById('confirm-action')
  if (!dialog) return
  const accept = dialog.querySelector('[value=accept]')
  let confirmed
  // Intercept before the editor clears its unsaved-changes warning.
  document.addEventListener('submit', event => {
    const button = event.submitter
    if (event.defaultPrevented || !button?.dataset.confirm || confirmed === button) return
    if (button.value === 'schedule' && !button.form.elements.schedule.value) return
    let message = button.value === 'publish'
      ? '《' + document.getElementById('title').value + '》将立即对所有读者可见。'
      : button.dataset.message
    if (button.value !== 'keep' && button.form.querySelector('.version-notice')) {
      message = '将用编辑器中的标题、别名和正文覆盖当前文稿。' + message
    }
    if (issue) {
      const tokenID = document.querySelector('.token-panel')?.dataset.tokenId
      if (event.target === issue && !tokenID) return
      if (tokenID && button.dataset.revokeId !== tokenID) {
        const reminder = '请先复制令牌 #' + tokenID + '，继续后将无法再次查看。'
        message = message ? message + ' ' + reminder : reminder
      }
    }
    if (!dialog.showModal) {
      if (!confirm(message)) event.preventDefault()
      return
    }
    event.preventDefault()
    dialog.querySelector('h2').textContent = button.dataset.confirm
    dialog.querySelector('p').textContent = message
    accept.textContent = button.textContent.trim()
    accept.classList.toggle('destructive', button.classList.contains('danger'))
    dialog.returnValue = ''
    dialog.addEventListener('close', () => {
      if (dialog.returnValue !== 'accept') return
      confirmed = button
      try { button.form.requestSubmit(button) } finally { confirmed = null }
    }, {once: true})
    dialog.showModal()
  }, true)
})()
