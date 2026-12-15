// Keep keyboard focus on the button while the list is open.
export function optionPicker(button, list, onSelect, position) {
  let active = -1

  function close() {
    list.hidden = true
    button.setAttribute('aria-expanded', 'false')
    button.removeAttribute('aria-activedescendant')
  }

  function highlight(index, scroll = true) {
    list.children[active]?.classList.remove('active')
    active = Math.max(0, Math.min(index, list.children.length - 1))
    const row = list.children[active]
    row.classList.add('active')
    button.setAttribute('aria-activedescendant', row.id)
    if (scroll) row.scrollIntoView({ block: 'nearest' })
  }

  function open() {
    if (!list.children.length) return
    list.hidden = false
    button.setAttribute('aria-expanded', 'true')
    position?.()
    const selected = Array.from(list.children).findIndex(row => row.getAttribute('aria-selected') === 'true')
    highlight(selected)
  }

  function choose(index) {
    close()
    list.querySelector('[aria-selected=true]')?.setAttribute('aria-selected', 'false')
    const row = list.children[index]
    row.setAttribute('aria-selected', 'true')
    onSelect(row, index)
  }

  list.onmousedown = event => event.preventDefault()
  list.onpointermove = event => {
    const row = event.target.closest('[role=option]')
    if (row && event.pointerType === 'mouse' && row !== list.children[active]) {
      highlight(Array.from(list.children).indexOf(row), false)
    }
  }
  list.onclick = event => {
    const row = event.target.closest('[role=option]')
    if (row) choose(Array.from(list.children).indexOf(row))
  }
  button.onblur = close
  button.onclick = () => list.hidden ? open() : close()
  button.onkeydown = event => {
    if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
      event.preventDefault()
      if (list.hidden) open()
      else highlight(active + (event.key === 'ArrowDown' ? 1 : -1))
    } else if (!list.hidden && ['Home', 'End', 'Escape', 'Enter', ' '].includes(event.key)) {
      event.preventDefault()
      if (event.key === 'Escape') close()
      else if (event.key === 'Home') highlight(0)
      else if (event.key === 'End') highlight(list.children.length - 1)
      else choose(active)
    }
  }
  return { choose, close }
}

export function servicePicker(button, list, onSelect) {
  let services = []
  const name = button.querySelector('.name')
  const endpoint = button.querySelector('.endpoint')
  const { choose, close } = optionPicker(button, list, (row, index) => {
    button.classList.remove('placeholder')
    name.textContent = row.querySelector('.name').textContent
    endpoint.textContent = row.querySelector('.endpoint').textContent
    onSelect(services[index])
  })

  function setServices(items) {
    close()
    services = items
    list.replaceChildren()
    button.disabled = !items.length
    button.classList.add('placeholder')
    name.textContent = items.length ? '请选择 B 端服务' : '正在获取 B 端服务…'
    endpoint.textContent = ''
    items.forEach(item => {
      const row = document.createElement('li')
      row.id = `service-${item.Target}`
      row.setAttribute('role', 'option')
      row.setAttribute('aria-selected', 'false')
      row.innerHTML = '<span class="name"></span><span class="endpoint"></span><span class="mark"><i><svg aria-hidden="true"><use href="#i-check"/></svg></i></span>'
      const label = row.querySelector('.name')
      label.textContent = label.title = item.Name || '未命名服务'
      row.querySelector('.endpoint').textContent = `TCP ${item.Target}`
      list.append(row)
    })
    if (items.length === 1) choose(0)
  }

  return { setServices, close }
}
