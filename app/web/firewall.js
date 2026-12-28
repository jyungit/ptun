import { request } from './api.js'

const messages = {
  checking: ['正在检查入站规则…', '正在核对默认 IPv4 网卡、网络类型、程序路径和 UDP 端口。'],
  applying: ['正在申请授权并复查规则…', '请在 Windows 弹窗中确认。关闭此窗口不会取消已提交的操作。'],
  profile: ['网络类型不匹配', '已有 UDP 放行规则适用于其他网络类型，未覆盖当前网络。'],
  port: ['UDP 端口不匹配', '已有放行规则使用其他端口。'],
  interface: ['网卡不匹配', '已有放行规则适用于其他网卡。'],
  missing: ['未找到匹配的 UDP 放行规则', '程序移动或重新解压后，原路径的规则可能不再适用。'],
  allowed: ['已找到匹配的 UDP 放行规则', ''],
  verified: ['复查通过，已找到匹配的放行规则', ''],
  blocked: ['发现可能冲突的阻止规则', '新增允许规则无法覆盖明确的阻止规则。请在 Windows 防火墙的入站规则中核对限制范围。'],
  restricted: ['已有规则限制了访问范围', '请检查来源地址、网卡类型等限制。为保留这些限制，ptun 不会新增规则。'],
  managed: ['此网络由策略管理', '请联系管理员核对域网络或入站策略。'],
  off: ['此网络的防火墙已关闭', '无需新增规则。建议启用防火墙，并检查路由器映射和 A 端网络。'],
  open: ['默认允许入站通信', '无需新增规则。请检查路由器映射和 A 端网络。'],
  cancelled: ['已取消授权', '未添加规则。需要时可以重新检查。'],
  changed: ['网络或共享状态已变化', '未添加规则。请重新检查当前网络。'],
  failed: ['无法完成授权或添加规则', '请重新检查。若仍然失败，请确认管理员权限和系统策略。'],
  unverified: ['尚未确认规则生效', '请重新检查当前网卡和入站规则。'],
  error: ['无法完成检查', '请确认本机有可用的默认 IPv4 网络，且 Windows PowerShell 可以读取防火墙规则。'],
}

export function firewallDialog($, revision) {
  const dialog = $('firewall'), open = $('openFirewall'), allow = $('firewallAllow'), retry = $('firewallRetry')
  const text = (id, value) => {
    if ($(id).textContent !== value) $(id).textContent = value
  }
  let state = {}, pending = false, error = '', stale = '', available = false
  function render() {
    const report = state.Firewall
    const busy = pending || ['checking', 'applying'].includes(report?.Code)
    open.hidden = !available || !!state.Paths || !!stale
    if (!dialog.open) return
    let [title, hint] = messages[report?.Code] || messages.error
    const canAllow = !!report?.ID && !state.Paths && available && !stale && !error && !busy
    allow.hidden = !canAllow
    retry.hidden = busy || !available || !!stale || !!state.Paths
    $('firewallNotice').hidden = !canAllow
    $('firewallScope').hidden = !report?.Interface
    if (report?.Interface) {
      const profiles = { Private: '专用', Public: '公用', Domain: '域', DomainAuthenticated: '域' }
      const profile = profiles[report.Profile]
      if (report.Code === 'profile' && profiles[report.OtherProfile]) {
        hint = '当前使用'+profile+'网络，找到的 UDP 放行规则适用于'+profiles[report.OtherProfile]+'网络。'
      }
      text('firewallNetwork', report.Interface+' · '+(profile || report.Profile))
      text('firewallPort', 'UDP '+report.Port)
      text('firewallProgram', report.Program)
      text('firewallNotice', '确认后将请求管理员授权。新规则仅适用于此网卡的'+profile+'网络，允许任意来源向上述程序和端口发送 UDP 数据。退出后规则保留，不开放 TCP 端口。')
    }
    text('firewallResult', state.Paths ? '已直连' : title)
    text('firewallHint', state.Paths ? 'QUIC 隧道已建立。' : hint || '正在等待 A 端自动重试。若仍未直连，请检查路由器端口映射、NAT 和 A 端网络。')
    text('firewallError', stale || error)
  }
  async function submit(action, ID) {
    if (pending || !available || stale) return
    pending = true
    error = ''
    const checking = action === 'firewallCheck'
    state = {...state, Firewall: checking ? {Code:'checking'} : {...state.Firewall, Code:'applying', ID:''}}
    render()
    try {
      const result = await request(action, undefined, revision(), undefined, {ID})
      state = {...state, Firewall:result.Data}
    } catch (e) {
      error = e.message
      state = {...state, Firewall:null}
    } finally {
      pending = false
      render()
    }
  }
  open.onclick = () => {
    dialog.showModal()
    if (['checking','applying'].includes(state.Firewall?.Code)) render()
    else submit('firewallCheck')
  }
  retry.onclick = () => submit('firewallCheck')
  allow.onclick = () => submit('firewallAllow', state.Firewall?.ID)
  return (snapshot, enabled, syncError) => {
    if (!pending) state = snapshot
    available = enabled
    stale = syncError
    if (!enabled && dialog.open) dialog.close()
    render()
  }
}
