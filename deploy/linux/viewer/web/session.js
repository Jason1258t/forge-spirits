// The private panel never loads this script. Mount only inside its main toolbar.
(() => {
  const form = document.createElement('form')
  form.method = 'post'
  form.action = '/auth/logout'
  form.innerHTML = `<button type="submit" title="Выйти" aria-label="Выйти">
    <svg width="19" height="19" viewBox="0 0 24 24" fill="none" stroke="currentColor"
      stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
      <path d="M9 21H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h4M16 17l5-5-5-5M21 12H9"/>
    </svg></button>`
  const button = form.querySelector('button')
  button.style.cssText = 'height:36px;padding:0 7px;color:var(--muted);gap:7px'
  if (matchMedia('(min-width: 1280px)').matches) button.append('Выйти')
  const root = document.getElementById('root')
  function mount() {
    const header = root.querySelector(':scope > header')
    if (header && !form.isConnected) header.append(form)
  }
  new MutationObserver(mount).observe(root, {childList:true})
  mount()

  async function check() {
    if (document.hidden) return
    try {
      const response = await fetch('/auth/session', {cache:'no-store', signal:AbortSignal.timeout(6000)})
      if (response.status === 401) location.replace('/')
    } catch { /* The panel handles temporary network loss. */ }
  }
  window.addEventListener('pageshow', check)
  document.addEventListener('visibilitychange', check)
  setInterval(check, 30000)
})()
