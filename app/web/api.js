// Only this tab needs the launch capability. Never put profile data in storage.
function launchToken() {
  const fragment = location.hash.slice(1)
  if (fragment) history.replaceState(null, '', location.pathname)
  try {
    if (fragment) sessionStorage.setItem('ptun', fragment)
    return sessionStorage.getItem('ptun')
  } catch {
    return fragment
  }
}
const token = launchToken()
const expired = '管理页已失效，请单击 ptun 托盘图标重新打开。'

export async function request(Action, Config, Revision, signal, { Port, ID } = {}) {
  if (!token) throw new Error(expired)
  let response
  try {
    response = await fetch('/api', {
      method: 'POST',
      mode: 'same-origin',
      redirect: 'error',
      headers: { 'Content-Type': 'application/json', Authorization: `Bearer ${token}` },
      body: JSON.stringify({ Action, Config, Revision, Port, ID }),
      signal,
    })
  } catch {
    throw new Error('无法连接本机管理服务，请确认 ptun 正在运行。')
  }
  if (response.status === 403) throw new Error(expired)
  const result = await response.json().catch(() => null)
  if (!response.ok || !result) throw new Error(result?.Error || '管理服务返回了无效响应。')
  return result
}
