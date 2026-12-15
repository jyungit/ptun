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
    const origin = 'http://127.0.0.1:32140'
    await page.route(origin + '/**', async (route) => {
      const req = route.request(),
        url = new URL(req.url())
      if (url.pathname === '/') return route.fulfill({ contentType: 'text/html; charset=utf-8', body: html })
      if (url.pathname !== '/api') return route.fulfill({ path: path.join(web, url.pathname) })
      assert.equal(req.headers().authorization, 'Bearer test-only')
      assert.equal(req.headers().origin, origin)
      const { Action, Config, Revision } = req.postDataJSON()
      let Data
      switch (Action) {
        case 'load':
          Data = settings
          break
        case 'status':
          Data = state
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
    assert.equal(await page.locator('#laneStats li').count(), 4)
    assert.equal(await id('rtt').innerText(), '24 ms')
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
