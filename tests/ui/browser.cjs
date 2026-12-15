const fs = require('node:fs')
const assert = require('node:assert/strict')
const { chromium } = require('playwright-core')

async function checkConnections(browser, { a, b, source, pid }) {
  const pages = await Promise.all([a,b].map(async url => {
    const page = await browser.newPage()
    page.setDefaultTimeout(6000)
    await page.goto(url)
    await page.click('#rows .sessions')
    await page.waitForSelector('#connectionRows tr:nth-child(2)')
    const first = page.locator('#connectionRows tr').first()
    assert.ok((await first.innerText()).includes('PID ' + pid))
    assert.equal(await first.locator('td:nth-child(4) span').innerText(), '4 B')
    assert.equal(await first.locator('td:nth-child(5) span').innerText(), '5 B')
    return page
  }))
  assert.equal(await pages[1].locator('#connectionSource').innerText(), '本机连接与服务进程')
  await pages[0].getByRole('button', { name: '断开会话 ' + source, exact: true }).click()
  await pages[0].click('#disconnectOk')
  for (const page of pages) {
    await page.waitForFunction(() => document.querySelectorAll('#connectionRows tr').length === 1)
  }
}

async function main() {
  const url = fs.readFileSync(0, 'utf8')
  const browser = await chromium.launch({
    executablePath: 'C:\\Program Files\\Google\\Chrome\\Application\\chrome.exe',
  })
  try {
    if (process.argv[2] === 'connections') {
      await checkConnections(browser, JSON.parse(url))
      return
    }
    const page = await browser.newPage()
    page.setDefaultTimeout(6000)
    const errors = []
    page.on('pageerror', (e) => errors.push(e.message))
    await page.goto(url)
    await page.click('#roleB')
    await page.waitForFunction(() => document.querySelector('#Pair').value.length === 39)
    assert.equal(page.url(), new URL(url).origin + '/')
    await page.click('#openSettings')
    await page.fill('#Host', '127.0.0.1')
    await page.fill('#Token', 'browser-test')
    await page.click('#apply')
    await page.click('#add')
    await page.fill('#targetPort', '5173')
    await page.click('#commit')
    await page.click('#save')
    await page.waitForFunction(() => !document.querySelector('#saved').textContent)
    await page.reload()
    await page.waitForSelector('#rows tr')
    assert.equal(await page.locator('#roleB').getAttribute('aria-pressed'), 'true')
    assert.equal(await page.locator('#rows .port:visible').innerText(), '5173')
    await page.close()
    const reopened = await browser.newPage()
    await reopened.goto(url)
    await reopened.waitForSelector('#rows tr', { timeout: 6000 })
    assert.deepEqual(errors, [])
  } finally {
    await browser.close()
  }
}
main().catch((e) => {
  console.error(e)
  process.exitCode = 1
})
