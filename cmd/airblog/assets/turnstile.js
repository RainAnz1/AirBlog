(() => {
  const container = document.getElementById('turnstile')
  const message = document.getElementById('check-status')
  const retry = document.getElementById('retry-check')
  const form = container.closest('form')
  const submit = form?.querySelector('button[type=submit]')
  let script
  let widget
  let timer

  function failed(reason) {
    clearTimeout(timer)
    if (submit) submit.disabled = true
    message.textContent = reason
    retry.hidden = false
  }

  async function verified(token) {
    clearTimeout(timer)
    retry.hidden = true
    if (form) {
      // Turnstile adds cf-turnstile-response to the form. The server validates it on submit.
      message.textContent = '验证已完成'
      submit.disabled = false
      return
    }
    message.textContent = '正在确认验证结果…'
    try {
      const endpoint = '/turnstile/verify'
      const response = await fetch(endpoint, {
        method: 'POST', body: new URLSearchParams({ 'cf-turnstile-response': token }),
        redirect: 'error', signal: AbortSignal.timeout?.(12000)
      })
      if (response.status !== 204) {
        failed(response.status === 403 ? '验证已失效，请重新验证。' : '验证服务暂时不可用，请稍后重试。')
        return
      }
      // Check the HttpOnly cookie first. A blocked cookie must not cause a reload loop.
      const check = await fetch(endpoint, {cache: 'no-store', redirect: 'error', signal: AbortSignal.timeout?.(8000)})
      if (check.status !== 204) {
        failed('无法保存验证结果，请允许 Cookie 后重试。')
        return
      }
      // A file response leaves the challenge document visible in this tab.
      if (location.pathname.startsWith('/downloads/')) {
        const download = document.createElement('a')
        download.href = location.pathname
        download.textContent = '重新下载'
        message.replaceChildren('验证通过，下载即将开始。', download)
      }
      location.reload()
    } catch {
      failed('连接失败，请检查网络后重试。')
    }
  }

  function render() {
    if (submit) submit.disabled = true
    retry.hidden = true
    message.textContent = '请按提示完成验证。'
    try {
      if (widget !== undefined) window.turnstile.remove(widget)
      widget = window.turnstile.render(container, {
        sitekey: container.dataset.sitekey,
        action: container.dataset.action,
        size: container.parentElement.clientWidth < 300 ? 'compact' : 'flexible',
        theme: document.documentElement.dataset.theme === 'dark' ? 'dark' : 'light',
        callback: verified,
        'error-callback': () => failed('验证组件运行失败，请重试或联系管理员。'),
        'expired-callback': () => failed('验证已过期，请重新验证。'),
        'timeout-callback': () => failed('验证超时，请重新验证。')
      })
    } catch {
      failed('组件无法显示，请检查网络及域名配置。')
    }
  }

  function load() {
    clearTimeout(timer)
    script?.remove()
    script = document.createElement('script')
    retry.hidden = true
    message.textContent = '正在加载人机验证…'
    timer = setTimeout(() => failed('加载超时，请检查网络后重试。'), 15000)
    script.src = 'https://challenges.cloudflare.com/turnstile/v0/api.js?render=explicit'
    script.async = true
    script.onerror = () => failed('无法加载 Cloudflare 验证组件，请检查网络或浏览器设置。')
    script.onload = () => {
      clearTimeout(timer)
      render()
    }
    document.head.append(script)
  }
  retry.addEventListener('click', () => {
    if (window.turnstile) render()
    else load()
  })
  form?.addEventListener('submit', event => {
    if (submit.disabled) event.preventDefault()
  })
  window.addEventListener('pageshow', event => {
    if (event.persisted) {
      if (form) render()
      else location.reload()
    }
  })
  load()
})()
