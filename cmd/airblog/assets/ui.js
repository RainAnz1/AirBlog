// Read preferences before paint. The server-rendered navigation also works without JS.
(() => {
  const root = document.documentElement
  function preference(key, value) {
    try {
      if (value) localStorage.setItem('airblog-' + key, value)
      return localStorage.getItem('airblog-' + key)
    } catch { return value }
  }
  root.classList.add('js')
  const systemDark = matchMedia('(prefers-color-scheme: dark)')
  function preferredTheme() {
    const saved = preference('theme')
    return saved === 'light' || saved === 'dark' ? saved : systemDark.matches ? 'dark' : 'light'
  }
  root.dataset.theme = preferredTheme()
  root.dataset.layout = preference('layout') === 'grid' ? 'grid' : 'list'

  // Keep article URLs shareable. Only restore the public listing's own filters.
  function restoreListingLinks() {
    const links = document.querySelectorAll('[data-back-to-list]')
    if (!links.length || !document.referrer) return
    const source = new URL(document.referrer)
    if (source.origin !== location.origin || source.pathname !== '/') return

    const target = new URL('/', location.origin)
    const filters = target.searchParams
    const query = source.searchParams.get('q')?.trim()
    const page = source.searchParams.get('page')
    if (source.searchParams.get('archive') === '1') filters.set('archive', '1')
    if (query && [...query].length <= 150) filters.set('q', query)
    if (/^([1-9]\d{0,3}|10000)$/.test(page) && page !== '1') filters.set('page', page)
    // A missing or moved entry still leads to the original list.
    target.hash = document.querySelector('[data-list-entry]')?.dataset.listEntry || ''
    let label = ''
    if (filters.has('q')) label = '返回搜索结果'
    else if (filters.has('archive')) label = '返回归档'
    else if (filters.has('page')) label = '返回第 ' + page + ' 页'
    for (const link of links) {
      link.href = target.href
      if (label) link.querySelector('span').textContent = label
    }
  }

  function enhanceArticle() {
    const template = document.getElementById('code-tools')
    if (!template) return
    let remaining = 256
    for (const code of document.querySelectorAll('.reader .prose pre > code')) {
      if (!code.textContent.trim()) continue
      const pre = code.parentElement
      const block = document.createElement('div')
      const tools = template.content.firstElementChild.cloneNode(true)
      block.className = 'code-block'
      tools.querySelector('span').textContent = code.className.match(/^language-(\S{1,32})$/)?.[1] || ''
      pre.before(block)
      block.append(tools, pre)
      if (--remaining === 0) break
    }

    // Recheck after rotation or zoom, without observing every code block.
    const prose = document.querySelector('.reader .prose')
    const blocks = [...prose.querySelectorAll('pre, table')]
    if (!blocks.length) return
    let width
    function updateScrollTargets() {
      if (width === prose.clientWidth) return
      width = prose.clientWidth
      const wide = blocks.map(block => block.scrollWidth > block.clientWidth)
      blocks.forEach((block, i) => {
        if (wide[i]) block.tabIndex = 0
        else block.removeAttribute('tabindex')
      })
    }
    if (window.ResizeObserver) new ResizeObserver(updateScrollTargets).observe(prose)
    else requestAnimationFrame(updateScrollTargets)
  }

  async function copyValue(button) {
    const key = button.dataset.copy
    const code = button.closest('.code-block')?.querySelector('pre > code')
    const input = key === 'url' || code ? null : document.getElementById(key)
    if (!code && !input && key !== 'url') return
    const value = code ? code.textContent : input ? input.value :
      new URL(button.dataset.permalink, location.origin).href
    const label = button.lastChild
    const initial = label.textContent
    // Preserve keyboard focus while suppressing repeated activations.
    button.setAttribute('aria-disabled', 'true')
    try {
      await navigator.clipboard.writeText(value)
      label.textContent = '已复制'
    } catch {
      if (code) {
        window.getSelection()?.selectAllChildren(code)
      } else if (input) {
        input.focus()
        input.select()
      } else {
        let link = document.getElementById('article-url')
        if (!link) {
          link = document.createElement('input')
          link.id = 'article-url'
          link.readOnly = true
          // Enter while copying a link must never submit the surrounding editor.
          link.setAttribute('form', '')
          link.setAttribute('aria-label', '文章链接')
          button.after(link)
        }
        link.value = value
        link.focus()
        link.select()
      }
      label.textContent = '请手动复制'
    } finally {
      setTimeout(() => {
        label.textContent = initial
        button.removeAttribute('aria-disabled')
      }, 1800)
    }
  }

  document.addEventListener('DOMContentLoaded', () => {
    document.addEventListener('click', event => {
      const button = event.target.closest('button[data-copy]')
      if (button && !button.disabled && button.getAttribute('aria-disabled') !== 'true') copyValue(button)
    })
    restoreListingLinks()
    enhanceArticle()
    const theme = document.querySelector('.theme')
    if (theme) {
      function showTheme(value) {
        root.dataset.theme = value
        theme.setAttribute('aria-checked', String(value === 'dark'))
        theme.title = value === 'dark' ? '切换到浅色模式' : '切换到深色模式'
      }
      showTheme(root.dataset.theme)
      theme.addEventListener('click', () => {
        const next = root.dataset.theme === 'dark' ? 'light' : 'dark'
        preference('theme', next)
        showTheme(next)
      })
      systemDark.addEventListener?.('change', () => showTheme(preferredTheme()))
      window.addEventListener('storage', event => {
        if (event.key === 'airblog-theme' || event.key === null) showTheme(preferredTheme())
      })
    }
    const layouts = document.querySelectorAll('button[data-layout]')
    function updateLayout() {
      layouts.forEach(button => button.setAttribute('aria-pressed', button.dataset.layout === root.dataset.layout))
    }
    layouts.forEach(button => button.addEventListener('click', () => {
      root.dataset.layout = preference('layout', button.dataset.layout)
      updateLayout()
    }))
    updateLayout()

    const groups = window.ResizeObserver && window.MutationObserver ? document.querySelectorAll('.segments') : []
    for (const group of groups) {
      let pendingLink
      function moveLens(active) {
        const width = active.offsetWidth
        group.style.setProperty('--tab-left', active.offsetLeft + 'px')
        group.style.setProperty('--tab-width', width + 'px')
        group.classList.add('ready')
      }
      function placeLens() {
        const active = pendingLink || group.querySelector('[aria-pressed=true], [aria-current]')
        if (active) moveLens(active)
      }
      function primaryClick(event) {
        return event.button === 0 && !event.metaKey && !event.ctrlKey && !event.shiftKey && !event.altKey
      }
      placeLens()
      group.addEventListener('pointerdown', event => {
        const target = event.target.closest('a, button')
        if (target && primaryClick(event)) moveLens(target)
      })
      group.addEventListener('pointercancel', placeLens)
      group.addEventListener('pointerleave', placeLens)
      // A normal click follows pointerup. Let it commit before restoring a cancelled press.
      group.addEventListener('pointerup', () => requestAnimationFrame(placeLens))
      const links = Array.from(group.querySelectorAll('a[href]'))
      if (links.length) {
        function resetLink() {
          pendingLink = null
          placeLens()
        }
        // Keep aria-current on the outgoing page. Follow only this tab's real navigation.
        if (window.navigation) {
          window.navigation.addEventListener('navigate', event => {
            pendingLink = links.find(link => link.href === event.destination.url)
            placeLens()
            if (pendingLink) event.signal.addEventListener('abort', resetLink, { once: true })
          })
        } else {
          group.addEventListener('click', event => {
            const link = event.target.closest('a[href]')
            if (!link || !primaryClick(event) || event.defaultPrevented ||
                (link.target && link.target !== '_self') || link.hasAttribute('download')) return
            pendingLink = link
            placeLens()
          })
        }
        window.addEventListener('pageshow', event => {
          if (event.persisted) resetLink()
        })
        window.addEventListener('keydown', event => {
          if (event.key === 'Escape' && pendingLink) resetLink()
        })
      }
      new ResizeObserver(placeLens).observe(group)
      new MutationObserver(placeLens).observe(group, {
        subtree: true, attributeFilter: ['aria-current', 'aria-pressed']
      })
    }
    if (matchMedia('(hover: hover) and (prefers-reduced-motion: no-preference)').matches) {
      for (const button of document.querySelectorAll('.button, .utilities .icon-button')) {
        button.addEventListener('pointermove', event => {
          const box = button.getBoundingClientRect()
          button.style.setProperty('--pull-x', ((event.clientX - box.left) / box.width - .5) * 6 + 'px')
          button.style.setProperty('--pull-y', ((event.clientY - box.top) / box.height - .5) * 5 + 'px')
        })
        button.addEventListener('pointerleave', () => {
          button.style.removeProperty('--pull-x')
          button.style.removeProperty('--pull-y')
        })
      }
    }
  })
})()
