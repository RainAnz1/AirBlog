(() => {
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
      const valid = item && /\.m(d|arkdown)$/i.test(item.name) && item.size <= 512 * 1024
      file.setCustomValidity(valid ? '' : '请选择一个不超过 512 KiB 的 .md 或 .markdown 文件。')
      if (!valid) file.reportValidity()
    })
  }

  const endpoint = document.getElementById('endpoint')
  if (endpoint) endpoint.value = new URL(endpoint.value, location.origin).href

  const dialog = document.getElementById('confirm-action')
  if (!dialog) return
  const accept = dialog.querySelector('[value=accept]')
  let confirmed
  // Intercept before the editor clears its unsaved-changes warning.
  document.addEventListener('submit', event => {
    const button = event.submitter
    if (!button?.dataset.confirm || confirmed === button) return
    const message = button.value === 'publish'
      ? '《' + document.getElementById('title').value + '》将立即对所有读者可见。'
      : button.dataset.message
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
