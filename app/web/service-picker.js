// Keep keyboard focus on the button while the list is open.
export function servicePicker(button, list, onSelect) {
  let services = [], selected = -1, active = -1
  const name = button.querySelector('.name')
  const endpoint = button.querySelector('.endpoint')

  function close() {
    list.hidden = true
    button.setAttribute('aria-expanded', 'false')
    button.removeAttribute('aria-activedescendant')
  }

  function highlight(index, scroll = true) {
    list.children[active]?.classList.remove('active')
    active = Math.max(0, Math.min(index, services.length - 1))
    const row = list.children[active]
    row.classList.add('active')
    button.setAttribute('aria-activedescendant', row.id)
    if (scroll) row.scrollIntoView({ block: 'nearest' })
  }

  function open() {
    list.hidden = false
    button.setAttribute('aria-expanded', 'true')
    highlight(selected)
  }

  function choose(index) {
    close()
    list.children[selected]?.setAttribute('aria-selected', 'false')
    selected = index
    const row = list.children[index]
    row.setAttribute('aria-selected', 'true')
    button.classList.remove('placeholder')
    name.textContent = row.querySelector('.name').textContent
    endpoint.textContent = row.querySelector('.endpoint').textContent
    onSelect(services[index])
  }

  function setServices(items) {
    close()
    services = items
    selected = active = -1
    list.replaceChildren()
    button.disabled = !items.length
    button.classList.add('placeholder')
    name.textContent = items.length ? '请选择 B 端服务' : '正在获取 B 端服务…'
    endpoint.textContent = ''
    items.forEach((item, i) => {
      const row = document.createElement('li')
      row.id = `service-${item.Target}`
      row.setAttribute('role', 'option')
      row.setAttribute('aria-selected', 'false')
      row.innerHTML = '<span class="name"></span><span class="endpoint"></span><span class="mark"><i><svg aria-hidden="true"><use href="#i-check"/></svg></i></span>'
      const label = row.querySelector('.name')
      label.textContent = label.title = item.Name || '未命名服务'
      row.querySelector('.endpoint').textContent = `TCP ${item.Target}`
      row.onmouseenter = () => highlight(i, false)
      row.onclick = () => choose(i)
      list.append(row)
    })
    if (items.length === 1) choose(0)
  }

  list.onmousedown = event => event.preventDefault()
  button.onblur = close
  button.onclick = () => list.hidden ? open() : close()
  button.onkeydown = event => {
    if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
      event.preventDefault()
      if (list.hidden) open()
      else highlight(active + (event.key === 'ArrowDown' ? 1 : -1))
    } else if (!list.hidden && ['Escape', 'Enter', ' '].includes(event.key)) {
      event.preventDefault()
      if (event.key === 'Escape') close()
      else choose(active)
    }
  }
  return { setServices, close }
}
