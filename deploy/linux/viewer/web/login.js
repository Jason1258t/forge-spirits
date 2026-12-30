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

const spirit = document.querySelector('.spirit')
const motion = matchMedia('(prefers-reduced-motion: no-preference)')
spirit.onclick = () => {
  if (!motion.matches) return
  const sprite = spirit.querySelector('svg')
  sprite.animate([{ scale: '.85' }, { scale: '1.22' }, { scale: '1' }], { duration: 520, easing: 'ease-out' })
  for (let i = 0; i < 16; i++) {
    const spark = document.createElementNS('http://www.w3.org/2000/svg', 'path')
    spark.setAttribute('d', 'M0 -4Q0 0 3 0Q0 0 0 4Q0 0 -3 0Q0 0 0 -4')
    spark.setAttribute('fill', '#fff1c8')
    sprite.append(spark)
    const rotation = 'rotate(' + i * 22.5 + 'deg) '
    const burst = spark.animate([
      { transform: rotation + 'translateY(-21px) scale(.3)', opacity: 0 },
      { opacity: 1, offset: .24 },
      { transform: rotation + 'translateY(-73px)', opacity: 0 },
    ], { duration: 920, delay: (i % 3) * 55, easing: 'ease-out', fill: 'both' })
    burst.onfinish = () => spark.remove()
  }
}
