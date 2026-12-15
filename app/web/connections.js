import { request } from './api.js'
import { optionPicker } from './service-picker.js'

const $ = id => document.getElementById(id)
const time = new Intl.DateTimeFormat('zh-CN', { hour: '2-digit', minute: '2-digit', second: '2-digit', hour12: false })
const timestamp = new Intl.DateTimeFormat('zh-CN', { dateStyle: 'short', timeStyle: 'medium', hour12: false })
const idleThreshold = 5000

function owner(row) {
  if (!row.PID) return '—'
  return (row.Process || '未知进程') + ' · PID ' + row.PID
}

export function connectionDialog({ bytes, clock, latency }) {
  const dialog = $('connections'), confirm = $('disconnect'), ok = $('disconnectOk')
  const body = $('connectionRows'), sort = $('connectionSort'), direction = $('sortDirection')
  const options = $('sort-options')
  const empty = $('connectionEmpty')
  const duration = ms => clock(Math.floor(ms / 1000))
  const speed = rate => rate == null ? '采样中' : bytes(Math.round(rate)) + '/s'
  let view, selected, descending = true
  const rows = new Map()
  let sortKey = options.querySelector('[aria-selected=true]').dataset.key

  // The dialog can shrink while polling. Keep the popup anchored even when
  // the last connection disappears or the dialog has its own scrollbar.
  function positionOptions() {
    if (options.hidden) return
    const rect = sort.parentElement.getBoundingClientRect()
    const below = innerHeight - rect.bottom - 14
    const above = rect.top - 14
    const upward = below < options.scrollHeight + 2 && above > below
    options.style.maxHeight = Math.max(0, upward ? above : below) + 'px'
    options.style.left = Math.max(8, rect.right - options.offsetWidth) + 'px'
    options.style.top = (upward ? rect.top - options.offsetHeight - 6 : rect.bottom + 6) + 'px'
  }
  for (const row of options.children) row.id = 'sort-' + row.dataset.key
  const picker = optionPicker(sort, options, row => {
    sortKey = row.dataset.key
    sort.querySelector('span').textContent = row.textContent
    render()
  }, positionOptions)
  new ResizeObserver(positionOptions).observe(dialog)
  window.addEventListener('resize', positionOptions)
  dialog.addEventListener('scroll', positionOptions)

  function createRow(item) {
    const tr = document.createElement('tr')
    for (let i = 0; i < 6; i++) tr.insertCell().innerHTML = '<span></span><small></small>'
    tr.cells[1].title = '建立于 ' + timestamp.format(item.Established)
    tr.cells[2].firstChild.className = 'state'
    const button = document.createElement('button')
    button.textContent = '断开'
    button.setAttribute('aria-label', '断开会话 ' + item.Source)
    button.onclick = () => {
      selected = item.ID
      $('disconnectInfo').textContent = [item.Source, owner(item), $('connectionPorts').textContent].join(' · ')
      $('disconnectError').textContent = ''
      ok.disabled = false
      confirm.showModal()
    }
    tr.insertCell().append(button)
    return tr
  }

  function render() {
    if (!view) return
    const entries = Array.from(rows.values()).sort(({ item: a }, { item: b }) =>
      (descending ? -1 : 1) * ((a[sortKey] ?? -1) - (b[sortKey] ?? -1)) || a.ID.localeCompare(b.ID))
    for (const [index, { tr, item }] of entries.entries()) {
      const cells = tr.cells
      function set(i, value, sub) {
        if (cells[i].firstChild.textContent !== value) cells[i].firstChild.textContent = value
        if (cells[i].lastChild.textContent !== sub) cells[i].lastChild.textContent = sub
      }
      set(0, item.Source, owner(item))
      cells[0].title = owner(item)
      set(1, duration(item.DurationMS), '建立 ' + latency(item.SetupMS))
      const idle = item.IdleMS >= idleThreshold
      cells[2].firstChild.dataset.tone = idle ? '' : 'on'
      set(2, idle ? '空闲 ' + duration(item.IdleMS) : '活跃',
        item.LastActivity ? time.format(item.LastActivity) : '暂无收发')
      cells[2].title = item.LastActivity ? timestamp.format(item.LastActivity) : ''
      set(3, bytes(item.Upload), speed(item.UpRate))
      set(4, bytes(item.Download), speed(item.DownRate))
      set(5, [...item.Lanes].sort((a,b) => a-b).join(' · '), '主路 ' + item.Lanes[0])
      if (body.rows[index] !== tr) body.insertBefore(tr, body.rows[index] || null)
    }
    $('connectionCount').textContent = String(rows.size)
    empty.hidden = rows.size > 0
    empty.textContent = '当前没有会话'
  }

  function update(list) {
    const ids = new Set(list.map(item => item.ID))
    for (const [id, row] of rows) {
      if (!ids.has(id)) {
        row.tr.remove()
        rows.delete(id)
      }
    }
    for (const item of list) {
      const old = rows.get(item.ID)
      if (old && item.DurationMS > old.item.DurationMS) {
        const seconds = (item.DurationMS - old.item.DurationMS) / 1000
        item.UpRate = (item.Upload - old.item.Upload) / seconds
        item.DownRate = (item.Download - old.item.Download) / seconds
      }
      rows.set(item.ID, { item, tr: old?.tr || createRow(item) })
    }
    render()
  }

  async function refresh(current) {
    clearTimeout(current.timer)
    current.controller?.abort()
    const controller = current.controller = new AbortController()
    try {
      const result = await request('connections', undefined, current.revision, controller.signal, current)
      if (controller.signal.aborted || current !== view) return
      $('connectionError').textContent = ''
      update(result.Data)
    } catch (e) {
      if (controller.signal.aborted || current !== view) return
      update([])
      $('connectionError').textContent = e.message
      empty.hidden = true
    } finally {
      if (current === view && !controller.signal.aborted) {
        current.timer = setTimeout(() => refresh(current), 1000)
      }
    }
  }

  ok.onclick = async () => {
    const current = view, ID = selected
    ok.disabled = true
    try {
      await request('disconnect', undefined, current.revision, undefined, { Port: current.Port, ID })
      if (current === view) {
        if (ID === selected) confirm.close()
        refresh(current)
      }
    } catch (e) {
      if (current === view && ID === selected) {
        $('disconnectError').textContent = e.message
        ok.disabled = false
      }
    }
  }
  confirm.onclose = () => {
    if (confirm.open) return
    selected = null
    $('disconnectInfo').textContent = ''
  }
  direction.onclick = () => {
    descending = !descending
    const label = descending ? '降序' : '升序'
    direction.classList.toggle('ascending', !descending)
    direction.querySelector('span').textContent = label
    direction.title = descending ? '切换为升序' : '切换为降序'
    direction.setAttribute('aria-label', '当前' + label + '，' + direction.title)
    render()
  }
  function clearView() {
    if (!view) return
    picker.close()
    clearTimeout(view.timer)
    view.controller.abort()
    view = null
    rows.clear()
    body.replaceChildren()
  }
  dialog.onclose = () => {
    if (!dialog.open) clearView()
  }

  return (mapping, server, revision) => {
    clearView()
    view = { Port: server ? mapping.Target : mapping.Local, revision }
    $('connectionName').textContent = mapping.Name || 'TCP ' + mapping.Target
    $('connectionPorts').textContent = (server ? '' : 'A ' + mapping.Local + ' → ') + 'B ' + mapping.Target
    $('connectionSource').textContent = server ? '本机连接与服务进程' : '来源与进程'
    $('connectionHint').textContent = (server
      ? 'B 端只显示本机连接与服务进程，建立耗时为本机服务连接耗时。'
      : '仅本机来源可识别进程，建立耗时包含隧道协商和 B 端连接服务的时间。') +
      '上传为 A → B，下载为 B → A。连续 5 秒无收发显示为空闲。'
    $('connectionCount').textContent = '…'
    $('connectionError').textContent = ''
    empty.textContent = '正在读取会话…'
    empty.hidden = false
    dialog.showModal()
    refresh(view)
  }
}
