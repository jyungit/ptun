const fs = require('node:fs'),
  { chromium } = require('playwright-core'),
  assert = require('node:assert/strict')
const path = require('node:path')
const root = path.resolve(__dirname, '../..')
const web = path.join(root, 'app', 'web')
const read = file => fs.readFileSync(path.join(web, file), 'utf8')
const shots = path.join(root, 'dist', 'ui-tests')
fs.mkdirSync(shots, { recursive: true })
async function main() {
  const browser = await chromium.launch({
    executablePath: 'C:\\Program Files\\Google\\Chrome\\Application\\chrome.exe',
    headless: true,
  })
  try {
    const page = await browser.newPage({ viewport: { width: 1024, height: 810 } })
    page.setDefaultTimeout(5000)
    const errors = []
    page.on('pageerror', (e) => errors.push(e.message))
    const version = fs.readFileSync(path.join(root, 'app', 'VERSION'), 'utf8').trim()
    const html = read('index.html')
      .replaceAll('__PTUN_OS__', 'windows')
      .replaceAll('__PTUN_VERSION__', version)
      .replace('<!--LOGO-->', read('logo.svg'))
      .replace('<!--NETWORK-->', read('network.svg'))
    let settings = {
      Role: 'A',
      Mappings: [],
      Services: [],
      Lanes: 4,
      Port: 7001,
      Host: '',
      Pair: '',
      Token: '',
      Router: '',
      UDP: 45173,
    }
    let state = {},
      revision = 0,
      calls = 0,
      failLookup = false
    let remoteServices = [
      { Name: '开发环境', Target: 5173 },
      { Name: '文件服务', Target: 8080 },
    ]
    let polls = 0, disconnected = [], approvals = 0
    const sessions = ['chrome.exe', '', 'msedge.exe', 'git.exe'].map((Process,i) => ({
      ID:'connection-'+i, Process, PID:Process ? 3341+i : 0,
      Source:(Process?'127.0.0.1:':'192.168.1.105:')+(51100+i),
      Established:Date.now()-(i+1)*540000, LastActivity:Date.now()-(i===1?68000:i*200),
      DurationMS:(i+1)*540000, IdleMS:i===1?68000:0, SetupMS:25+i*7,
      Lanes:i===1?[2,4]:[1,3,4,2], Upload:124442*(i+1), Download:2401200*(4-i)
    }))
    const origin = 'http://127.0.0.1:32140'
    await page.route(origin + '/**', async (route) => {
      const req = route.request(),
        url = new URL(req.url())
      if (url.pathname === '/') return route.fulfill({ contentType: 'text/html; charset=utf-8', body: html })
      if (url.pathname !== '/api') return route.fulfill({ path: path.join(web, url.pathname) })
      assert.equal(req.headers().authorization, 'Bearer test-only')
      assert.equal(req.headers().origin, origin)
      const { Action, Config, Revision, Port, ID } = req.postDataJSON()
      let Data
      switch (Action) {
        case 'load':
          Data = settings
          break
        case 'status':
          Data = state
          break
        case 'firewallCheck':
          assert.equal(Revision,revision)
          assert.equal(settings.Role,'B')
          Data = state.Firewall = {Code:'profile',ID:'scope',Interface:'WLAN',Profile:'Private',OtherProfile:'Public',
            Program:'C:\\Tools\\ptun\\ptun.exe',Port:settings.UDP}
          break
        case 'firewallAllow':
          assert.equal(Revision,revision)
          assert.equal(ID,'scope')
          assert.equal(Config,undefined)
          approvals++
          Data = state.Firewall = {...state.Firewall,Code:'applying',ID:''}
          break
        case 'speedStart':
          assert.equal(Revision,revision)
          assert.equal(Config.Lanes,2)
          state.Speed={Phase:'download',DownloadMS:2000,Lanes:[1,2].map(Number=>({Number,Download:12500000,Upload:0}))}
          break
        case 'speedCancel':
          state.Speed.Phase='cancelled'
          break
        case 'connections':
          assert.equal(Port, 15173)
          assert.equal(Revision,revision)
          polls++
          Data = sessions.filter(s => !disconnected.includes(s.ID)).map((s,i) => ({
            ...s, DurationMS:s.DurationMS+polls*1000,
            Download:s.Download+(s.PID?polls*(i+1)*1024:0),
            Upload:s.Upload+(s.PID?polls*512:0)
          }))
          break
        case 'disconnect':
          assert.equal(Revision,revision)
          assert.equal(Port,15173)
          disconnected.push(ID)
          state.Ports[15173].Active--
          break
        case 'newPair':
          Data = 'BBBB-CCCC-DDDD-EEEE-FFFF-GGGG-HHHH-IIII'
          break
        case 'services':
          calls++
          if (failLookup) return route.fulfill({ status: 400, json: { Error: 'B 端离线' } })
          Data = remoteServices
          break
        default:
          assert.equal(Revision, revision++)
          if (Action === 'map') settings.Mappings.push(Config.Mappings[0])
          else if (Action === 'stop') state = {}
          else {
            settings = Config
            if (Action === 'start')
              state = {
                Running: true,
                Ports: {15173:{Active:4}},
                Paths: 4,
                Lanes: [22, 23, 25, 26].map((RTT, i) => ({ Number: i+1, State: 'healthy', RTT })),
                Seconds: 12,
                RTT: 24,
                Received: 524280,
                Sent: 29100,
                Exchanged: true,
                FRP: 'ready',
              }
          }
          Data = Action === 'stop' ? state : settings
      }
      return route.fulfill({ json: { Data, Revision: revision, Version: version } })
    })
    await page.goto(origin + '/#test-only')
    await page.waitForSelector('#toggle:enabled')
    assert.equal(page.url(), origin + '/')
    const shot = async (name) => {
      console.log(name, await page.evaluate(() => [document.body.scrollHeight, document.body.scrollWidth]))
      await page.screenshot({ path: path.join(shots, name + '.png'), fullPage: true })
    }
    const id = (sel) => page.locator('#' + sel)
    assert.equal(await id('version').innerText(), 'v' + version)
    await shot('home')
    await id('openSettings').click()
    await id('importBtn').click()
    await id('paste').evaluate((input) => {
      const data = new DataTransfer()
      data.setData('text/plain', 'serverAddr = "frp.example.com"\nserverPort = 7001\nauth.token="test-only"')
      input.dispatchEvent(
        new ClipboardEvent('paste', { clipboardData: data, cancelable: true, bubbles: true }),
      )
    })
    assert.equal(await id('Token').inputValue(), 'test-only')
    await page.locator('[data-eye=Token]').click()
    assert.equal(await id('Token').getAttribute('type'), 'text')
    await page.locator('[data-eye=Token]').click()
    await page.locator('#laneChoices button').nth(2).click()
    await shot('settings')
    await page.locator('#laneChoices button').nth(3).click()
    await id('apply').click()
    await id('roleB').click()
    async function add(name, local, target) {
      await id('add').click()
      if (local) await id('manual').click()
      else assert.ok(await id('allowLAN').isHidden())
      await id('ruleName').fill(name)
      if (local) await id('localPort').fill(String(local))
      await id('targetPort').fill(String(target))
      await id('commit').click()
    }
    await add('开发环境', null, 5173)
    await add('文件服务', null, 8080)
    await id('openSettings').click()
    await id('UDP').fill('45175')
    await id('apply').click()
    await id('save').click()
    await id('toast').waitFor({ state: 'visible' })
    await id('toast').waitFor({ state: 'hidden' })
    await shot('b')
    assert.ok(await id('openFirewall').isHidden())
    await id('toggle').click()
    await page.waitForSelector('#toggle.stop')
    state = {...state, Paths:0, Lanes:[]}
    await id('openFirewall').click()
    await id('firewallAllow').waitFor()
    assert.equal(await id('firewallResult').innerText(),'网络类型不匹配')
    assert.match(await id('firewallHint').innerText(),/专用网络.*公用网络/)
    assert.equal(await id('firewallNetwork').innerText(),'WLAN · 专用')
    assert.equal(await id('firewallPort').innerText(),'UDP 45175')
    await shot('firewall')
    await page.setViewportSize({width:360, height:740})
    assert.ok(await id('firewall').evaluate(el=>el.scrollWidth<=el.clientWidth))
    await shot('firewall-narrow')
    await page.keyboard.press('Escape')
    assert.equal(approvals,0)
    await id('openFirewall').click()
    await id('firewallAllow').click()
    await page.waitForFunction(()=>document.querySelector('#firewallResult').textContent.includes('正在申请'))
    state.Firewall.Code='cancelled'
    await page.waitForFunction(()=>document.querySelector('#firewallResult').textContent==='已取消授权')
    assert.ok(await id('firewallAllow').isHidden())
    await id('firewallRetry').click()
    await id('firewallAllow').click()
    await page.waitForFunction(()=>document.querySelector('#firewallResult').textContent.includes('正在申请'))
    state.Firewall.Code='verified'
    await page.waitForFunction(()=>document.querySelector('#firewallResult').textContent.includes('复查通过'))
    assert.equal(await id('title').innerText(),'正在直连')
    state.Paths=1
    await page.waitForFunction(()=>document.querySelector('#firewallResult').textContent==='已直连')
    await page.keyboard.press('Escape')
    assert.ok(await id('openFirewall').isHidden())
    assert.equal(approvals,2)
    await page.setViewportSize({width:1024,height:810})
    await id('toggle').click()
    await id('roleA').click()
    assert.equal(calls, 0)
    await id('add').click()
    await page.waitForSelector('#sharedService:enabled')
    const picker = page.getByRole('combobox', { name: /B 端共享服务/ })
    const options = page.getByRole('option')
    await picker.click()
    assert.equal(await options.count(), 2)
    await options.last().click()
    assert.equal(await id('localPort').inputValue(), '8080')
    await picker.click()
    await picker.press('ArrowUp')
    await picker.press('Escape')
    assert.ok(await id('rule').isVisible())
    assert.match(await picker.innerText(), /文件服务/)
    await picker.click()
    await picker.press('ArrowUp')
    await picker.press('Enter')
    assert.equal(await id('ruleName').inputValue(), '开发环境')
    assert.equal(await id('targetPort').inputValue(), '5173')
    assert.ok(await id('targetPort').isHidden())
    assert.ok(await id('ruleName').isHidden())
    assert.equal(await id('localPort').inputValue(), '5173')
    await id('localPort').fill('15173')
    await picker.click()
    await picker.press('ArrowDown')
    await picker.press('Enter')
    assert.equal(await id('targetPort').inputValue(), '8080')
    assert.equal(await id('localPort').inputValue(), '15173')
    await picker.click()
    await options.first().click()
    await picker.click()
    await page.mouse.move(0, 0)
    assert.equal(await page.getByRole('option', { selected: true }).count(), 1)
    await shot('service-picker')
    await page.locator('#rule h2').click()
    assert.equal(await picker.getAttribute('aria-expanded'), 'false')
    await page.waitForTimeout(300)
    await shot('discovery')
    assert.equal(await id('allowLAN').isChecked(), false)
    await id('commit').click()
    remoteServices = [{ Name: '<b>updated</b>', Target: 8080 }]
    await id('toggle').click()
    await page.waitForTimeout(900)
    assert.equal(calls, 1)
    await id('add').click()
    await page.waitForSelector('#sharedService:enabled')
    assert.equal(calls, 2)
    assert.match(await picker.innerText(), /<b>updated<\/b>/)
    assert.equal(await id('targetPort').inputValue(), '8080')
    assert.equal(await id('ruleName').inputValue(), '<b>updated</b>')
    await id('localPort').fill('18080')
    await id('allowLAN').check()
    assert.match(await id('example').innerText(), /18080.*所有 IPv4 网卡/)
    await shot('allow-lan')
    await id('commit').click()
    await page.waitForSelector('#rows tr:nth-child(2)')
    assert.equal(await page.locator('#rows tr').count(), 2)
    assert.equal(await page.locator('#rows .label').nth(1).innerText(), '<b>updated</b>')
    await id('toggle').click()
    await page.locator('[data-action=edit]').last().click()
    assert.ok(await id('allowLAN').isChecked())
    await id('ruleName').fill('文件服务')
    await id('commit').click()
    failLookup = true
    await id('add').click()
    await page.waitForSelector('#targetPort')
    assert.ok((await id('pickerHint').innerText()).includes('B 端离线'))
    assert.ok(await id('targetPort').isEditable())
    assert.equal(await id('allowLAN').isChecked(), false)
    await page.locator('#rule [data-dismiss]').click()
    failLookup = false
    await add('临时服务', 15173, 9000)
    assert.ok((await id('ruleError').innerText()).includes('15173'))
    await id('localPort').fill('19000')
    await id('commit').click()
    await page.locator('[data-action=toggle]').last().click()
    await page.locator('[data-action=edit]').last().click()
    await id('ruleName').fill('预览服务')
    await id('commit').click()
    await id('save').click()
    await id('toast').waitFor({ state: 'visible' })
    await id('toast').waitFor({ state: 'hidden' })
    await page.mouse.move(0, 0)
    await page.waitForTimeout(200)
    await shot('mapped')
    await id('toggle').click()
    await page.mouse.move(0, 0)
    await page.waitForTimeout(200)
    await shot('active')
    assert.equal(polls,0)
    await page.locator('#rows .sessions:visible').click()
    await page.waitForSelector('#connectionRows tr:nth-child(4)')
    const firstRow = page.locator('#connectionRows tr').first()
    assert.match(await firstRow.innerText(),/git.exe/)
    assert.match(await id('connectionRows').innerText(),/空闲/)
    const sort = page.getByRole('combobox', {name: '排序方式'})
    const sortMenu = id('sort-options')
    assert.equal(await sort.evaluate(el => el.tagName), 'BUTTON')
    await sort.click()
    assert.equal(await sortMenu.getByRole('option').count(), 7)
    await sort.press('ArrowDown')
    await sort.press('Escape')
    assert.ok(await id('connections').isVisible())
    assert.ok(await sortMenu.isHidden())
    assert.equal(await sort.innerText(), '连接时长')
    await sort.click()
    await sortMenu.getByRole('option', {name:'累计下载'}).click()
    assert.equal(await sort.innerText(), '累计下载')
    assert.match(await firstRow.innerText(),/chrome.exe/)
    await page.waitForFunction(() => document.querySelector('#connectionRows').innerText.includes('512 B/s'))
    await shot('connections')
    await sort.click()
    assert.equal(await sortMenu.getByRole('option', {selected:true}).innerText(), '累计下载')
    await page.mouse.move(0,0)
    await shot('sort-menu')
    const control = await page.locator('.flowSort').boundingBox()
    const menu = await sortMenu.boundingBox()
    await page.screenshot({path:path.join(shots,'sort-preview.png'),clip:{
      x:control.x-16,y:control.y-16,width:control.width+32,height:menu.y+menu.height-control.y+32
    }})
    await id('connectionTitle').click()
    assert.ok(await sortMenu.isHidden())
    await page.setViewportSize({width:360,height:740})
    await shot('connections-narrow')
    await sort.click()
    await shot('sort-narrow')
    assert.ok(await sortMenu.evaluate(el => {
      const r=el.getBoundingClientRect()
      return r.left>=0 && r.right<=innerWidth && r.bottom<=innerHeight && r.top>=0
    }))
    await sort.press('Tab')
    assert.ok(await sortMenu.isHidden())
    assert.ok(await id('sortDirection').evaluate(el => el===document.activeElement))
    assert.ok(await id('connections').evaluate(el => el.scrollWidth <= el.clientWidth && el.querySelector('.flowList').scrollWidth <= el.querySelector('.flowList').clientWidth))
    await page.setViewportSize({width:650,height:365})
    await sort.press('ArrowDown')
    await sort.press('End')
    assert.ok(await sortMenu.evaluate(el => {
      const box=el.getBoundingClientRect(), last=el.lastElementChild.getBoundingClientRect()
      return el.scrollTop>0 && last.bottom<=box.bottom+1 && box.bottom<=innerHeight && box.top>=0
    }))
    await sort.press('Enter')
    assert.equal(await sort.innerText(), '下载速度')
    await page.setViewportSize({width:1024,height:810})
    assert.match(await firstRow.innerText(),/git.exe/)
    await id('sortDirection').click()
    assert.equal(await id('sortDirection').innerText(), '升序')
    assert.match(await firstRow.innerText(),/192.168.1.105/)
    await firstRow.locator('button').click()
    await page.locator('#disconnect [data-dismiss]').click()
    assert.deepEqual(disconnected,[])
    await firstRow.locator('button').click()
    await id('disconnectOk').click()
    await page.waitForFunction(() => document.querySelectorAll('#connectionRows tr').length === 3)
    assert.deepEqual(disconnected,['connection-1'])
    await page.keyboard.press('Escape')
    await page.waitForSelector('#connections',{state:'hidden'})
    const stopped = polls
    await page.waitForTimeout(1200)
    assert.equal(polls,stopped)
    assert.equal(await page.locator('#connectionRows tr').count(),0)
    assert.equal(await page.locator('#laneStats li').count(), 4)
    assert.equal(await id('rtt').innerText(), '24 ms')
    await id('openSpeed').click()
    await id('speedCount').selectOption('2')
    await id('speedRun').click()
    await page.waitForFunction(()=>document.querySelector('#downRate').textContent==='100.00')
    assert.equal(await id('downBytes').innerText(),'12.50 MB/s')
    await id('speedRun').click()
    await page.waitForFunction(()=>document.querySelector('#speedStatus').textContent.includes('已取消'))
    await id('speedRun').click()
    await page.waitForFunction(()=>document.querySelector('#speedStatus').textContent.includes('正在下载'))
    Object.assign(state.Speed,{Phase:'done',DownloadMS:5000,UploadMS:5000,
      Lanes:[1,2].map(Number=>({Number,Download:150000000,Upload:31250000}))})
    await page.waitForFunction(()=>document.querySelector('#upRate').textContent==='100.00')
    await shot('speed')
    await page.setViewportSize({width:360,height:740})
    assert.ok(await id('speed').evaluate(el=>el.scrollWidth<=el.clientWidth))
    await shot('speed-narrow')
    await page.keyboard.press('Escape')
    await page.setViewportSize({width:1024,height:810})
    const healthy = state
    state = { ...healthy, Paths: 2, RTT: 11, Lanes: [
      { Number: 1, State: 'healthy', RTT: 22 },
      { Number: 2, State: 'timeout', RTT: 1736477 },
      { Number: 3, State: 'reconnecting' },
      { Number: 4, State: 'healthy', RTT: 0 },
    ] }
    await page.waitForSelector('#laneStats [data-state=timeout]')
    assert.equal(await id('paths').innerText(), '2 / 4 路')
    assert.equal(await id('rtt').innerText(), '11 ms')
    assert.deepEqual(await page.locator('#laneStats b').allTextContents(), ['22 ms', '—', '—', '< 1 ms'])
    assert.deepEqual(await page.locator('#laneStats .state').allTextContents(), ['正常', '超时', '重连中', '正常'])
    await shot('lanes')
    await page.setViewportSize({ width: 360, height: 740 })
    await shot('lanes-narrow')
    assert.ok(await page.evaluate(() => document.body.scrollWidth <= innerWidth))
    state = { ...healthy, Paths: 0, RTT: 0, Lanes: healthy.Lanes.map(l => ({...l, State:'timeout'})) }
    await page.waitForFunction(() => document.querySelector('#paths').textContent === '0 / 4 路')
    assert.equal(await id('rtt').innerText(), '—')
    assert.equal(await id('title').innerText(), '正在恢复直连')
    state = healthy
    await page.waitForFunction(() => document.querySelectorAll('#laneStats [data-state=healthy]').length === 4)
    await page.setViewportSize({ width: 1024, height: 810 })
    await page.reload()
    await page.waitForSelector('#toggle.stop')
    assert.equal(await page.locator('#rows tr').count(), 3)
    assert.equal(calls, 4)
    assert.equal(await page.locator('#rows .lanTag').count(), 1)
    assert.equal(await page.locator('#rows tr:nth-child(2) .lanTag').innerText(), '局域网')
    await id('openSettings').click()
    assert.ok(await id('Host').isDisabled())
    await page.keyboard.press('Escape')
    await id('toggle').click()
    await page.locator('[data-action=delete]').last().click()
    await id('removeOk').click()
    assert.equal(await page.locator('#rows tr').count(), 2)
    for (const [width, height] of [
      [860, 630],
      [650, 520],
      [360, 740],
    ]) {
      await page.setViewportSize({ width, height })
      await shot('home' + width)
      assert.ok(await page.evaluate(() => document.body.scrollWidth <= innerWidth))
    }
    await page.locator('[data-action=edit]').last().click()
    await id('allowLAN').uncheck()
    await id('commit').click()
    assert.equal(await page.locator('#rows .lanTag').count(), 0)
    remoteServices = Array.from({ length: 20 }, (_, i) => ({ Name: `共享服务 ${i}`, Target: 9000 + i }))
    await id('add').click()
    await picker.click()
    await options.last().click()
    await picker.click()
    await shot('service-picker-narrow')
    assert.ok(await id('service-options').evaluate(el => el.scrollTop > 0 && el.scrollWidth <= el.clientWidth))
    await picker.press('Tab')
    assert.equal(await picker.getAttribute('aria-expanded'), 'false')
    assert.equal(await id('localPort').inputValue(), '9019')
    await page.keyboard.press('Escape')
    assert.ok(await id('rule').isHidden())
    assert.deepEqual(errors, [])
  } finally {
    await browser.close()
  }
}
main().catch((e) => {
  console.error(e)
  process.exitCode = 1
})
