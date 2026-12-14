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
  root.dataset.theme = preference('theme') || (matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light')
  root.dataset.layout = preference('layout') === 'grid' ? 'grid' : 'list'

  document.addEventListener('DOMContentLoaded', () => {
    document.querySelector('.theme')?.addEventListener('click', () => {
      root.dataset.theme = preference('theme', root.dataset.theme === 'dark' ? 'light' : 'dark')
    })
    const layouts = document.querySelectorAll('button[data-layout]')
    function updateLayout() {
      layouts.forEach(button => button.setAttribute('aria-pressed', button.dataset.layout === root.dataset.layout))
    }
    layouts.forEach(button => button.addEventListener('click', () => {
      root.dataset.layout = preference('layout', button.dataset.layout)
      updateLayout()
    }))
    updateLayout()

    for (const group of document.querySelectorAll('.segments')) {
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

    for (const button of document.querySelectorAll('[data-copy]')) {
      button.addEventListener('click', async () => {
        const input = document.getElementById(button.dataset.copy)
        const value = input ? input.value : location.href
        const label = button.lastChild
        const initial = label.textContent
        button.disabled = true
        try {
          await navigator.clipboard.writeText(value)
          label.textContent = '已复制'
        } catch {
          if (input) input.select()
          label.textContent = input ? '请手动复制' : '请复制地址栏链接'
        }
        setTimeout(() => {
          label.textContent = initial
          button.disabled = false
        }, 1800)
      })
    }
  })
})()
