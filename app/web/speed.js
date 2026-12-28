export function speedDialog($, rpc) {
  const button = $('speedRun'), count = $('speedCount'), rows = $('speedRows')
  let running = false, busy = false, error = '', lastPhase
  const format = (n, ms, factor = 8) => n && ms ? (factor * n / ms / 1000).toFixed(2) : '—'
  const labels = {
    download: '正在下载', upload: '正在上传', done: '测速完成',
    cancelled: '测速已取消', failed: '测速中断'
  }
  button.onclick = async () => {
    if (busy) return
    button.disabled = busy = true
    error = ''
    try {
      await rpc(running ? 'speedCancel' : 'speedStart', { Lanes: Number(count.value) })
      render(await rpc('status'), false)
    } catch (e) {
      $('speedStatus').textContent = error = e.message
    } finally {
      busy = false
      button.disabled = !running && !Number(count.dataset.paths)
    }
  }

  function render(state, server) {
    const v = state.Speed || {}, lanes = v.Lanes || []
    const paths = state.Running && !state.Stopping ? state.Paths || 0 : 0
    running = v.Phase === 'download' || v.Phase === 'upload'
    $('openSpeed').hidden = server || (!paths && !running && !v.Phase)
    $('openSpeed').lastElementChild.textContent = running ? '测速中…' : '直连测速'
    if (count.dataset.paths !== String(paths)) {
      const selected = Number(count.value)
      count.dataset.paths = paths
      count.replaceChildren(new Option('全部健康线路（' + paths + ' 路）', '0'))
      for (let i = 1; i <= paths; i++) count.add(new Option(i + ' 路', String(i)))
      if (selected <= paths) count.value = String(selected)
    }
    count.disabled = running || busy || !paths
    button.disabled = busy || (!running && !paths)
    button.textContent = running ? '取消测速' : v.Phase ? '重新测速' : '开始测速'
    if (v.Phase !== lastPhase) error = ''
    lastPhase = v.Phase
    const down = v.DownloadMS || 0, up = v.UploadMS || 0
    const progress = Math.min(50, down / 100) + Math.min(50, up / 100)
    $('speedProgress').value = v.Phase === 'done' ? 100 : Math.min(99, progress)
    const message = labels[v.Phase] ? labels[v.Phase] + ' · ' + lanes.length + ' 路' : '准备就绪'
    $('speedStatus').textContent = error || v.Error || (!paths ? '等待直连' : message)
    for (const [key, prefix, ms] of [['Download', 'down', down], ['Upload', 'up', up]]) {
      const total = lanes.reduce((n, lane) => n + lane[key], 0)
      $(prefix + 'Rate').textContent = format(total, ms)
      $(prefix + 'Bytes').textContent = format(total, ms, 1) + ' MB/s'
    }
    rows.replaceChildren(...lanes.map(lane => {
      const row = document.createElement('div')
      for (const item of ['第 ' + lane.Number + ' 路', '↓ ' + format(lane.Download, down), '↑ ' + format(lane.Upload, up)]) {
        const cell = document.createElement('span')
        cell.textContent = item
        row.append(cell)
      }
      return row
    }))
  }
  return render
}
