const field = document.getElementById('password')
const toggle = document.querySelector('.password button')
const caps = document.querySelector('small')
toggle.hidden = false
toggle.onclick = () => {
  const reveal = field.type === 'password'
  field.type = reveal ? 'text' : 'password'
  toggle.setAttribute('aria-label', reveal ? 'Скрыть пароль' : 'Показать пароль')
}
field.onkeyup = field.onkeydown = e => { caps.hidden = !e.getModifierState('CapsLock') }
field.onblur = () => { caps.hidden = true }
if (matchMedia('(pointer: fine)').matches) field.focus()
