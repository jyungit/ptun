const fs = require('node:fs'), {chromium}=require('playwright-core'), assert=require('node:assert/strict');
const path=require('node:path')
const root=path.resolve(__dirname,'../..')
const read=f=>fs.readFileSync(path.join(root,'app','web',f),'utf8')
const shots=path.join(root,'dist','ui-tests')
fs.mkdirSync(shots,{recursive:true})
async function main(){
const browser=await chromium.launch({executablePath:"C:\\Program Files\\Google\\Chrome\\Application\\chrome.exe",headless:true});
try{
const page=await browser.newPage({viewport:{width:1024,height:810}});
page.on('pageerror',e=>console.log(e.message));page.on("console",m=>{if(m.type()==='error')console.log(m.text())})
const version=fs.readFileSync(path.join(root,'app','VERSION'),'utf8').trim()
const head=read("index.html").replaceAll('__PTUN_VERSION__',version).replace('/*STYLE*/',()=>read('style.css')).replace('<!--LOGO-->',read('logo.svg')).replace('<!--NETWORK-->',read('network.svg'))
await page.evaluate(()=>{
window.settings={Role:"A",Mappings:[],Services:[],Lanes:4,Port:7001,Host:"",Pair:"",Token:"",Router:"",UDP:45173};window.v={};
window.ptunCall=async(_,name,c)=>{
 if(name==='load')return settings; if(name==='tray')return true;
 if(name==='status')return v;
 if(name==='stop')return v={};
 if(name==='newPair')return 'BBBB-CCCC-DDDD-EEEE-FFFF-GGGG-HHHH-IIII';
 if(name==='services'){
  window.calls=(window.calls||0)+1;
  return null;
 }
 if(name==='servicesResult'){
  if(window.failLookup)throw Error("B 端离线");
  return window.remoteServices||[{Name:'开发环境',Target:5173},{Name:'文件服务',Target:8080}];
 }
 if(name==='cancelServices')return null;
 if(name==='map'){settings.Mappings.push(c.Mappings[0]);return settings}
 if(name==='start')v={Running:true,Paths:4,Seconds:12,RTT:24,Received:524280,Sent:29100,Exchanged:true,FRP:'ready'};
 return settings=c;
}
})
await page.setContent(head.replace('/*APP*/',()=>read('app.js')))
const shot=async name=>{console.log(name,await page.evaluate(()=>[document.body.scrollHeight,document.body.scrollWidth]));await page.screenshot({path:path.join(shots,name+'.png'),fullPage:true})}
const id=sel=>page.locator('#'+sel)
assert.equal(await id('version').innerText(),'v'+version)
await shot('home')
await id("openSettings").click()
await id('importBtn').click()
await id('paste').evaluate(input=>{
 const data=new DataTransfer();data.setData('text/plain','serverAddr = "frp.example.com"\nserverPort = 7001\nauth.token="test-only"');
 input.dispatchEvent(new ClipboardEvent('paste',{clipboardData:data,cancelable:true,bubbles:true}))
})
assert.equal(await id('Token').inputValue(),'test-only')
await page.locator('[data-eye=Token]').click()
assert.equal(await id('Token').getAttribute('type'),'text')
await page.locator('[data-eye=Token]').click()
await page.locator('#laneChoices button').nth(2).click()
await shot('settings')
await page.locator('#laneChoices button').nth(3).click()
await id('apply').click()
await id('roleB').click()
async function add(name,local,target){
 await id('add').click()
 if(local)await id('manual').click()
 await id('ruleName').fill(name)
 if(local)await id('localPort').fill(String(local))
 await id('targetPort').fill(String(target))
 await id('commit').click()
}
await add('开发环境',null,5173)
await add('文件服务',null,8080)
await id('openSettings').click()
await id('UDP').fill('45175')
await id('apply').click()
await id('save').click()
await page.evaluate(()=>document.querySelector('#toast').hidden=true)
await shot('b')
await id('roleA').click()
assert.equal(await page.evaluate(()=>window.calls||0),0)
await id('add').click()
assert.equal(await page.locator('#sharedService option').count(),3)
await id('sharedService').selectOption('5173')
assert.equal(await id('ruleName').inputValue(),'开发环境')
assert.equal(await id('targetPort').inputValue(),'5173')
assert.ok(await id('targetPort').isHidden())
assert.ok(await id('ruleName').isHidden())
assert.equal(await id('localPort').inputValue(),'5173')
await id('localPort').fill('15173')
await page.waitForTimeout(300)
await shot('discovery')
await id('commit').click()
await page.evaluate(()=>window.remoteServices=[{Name:'<b>updated</b>',Target:8080}])
await id('toggle').click()
await page.waitForTimeout(900)
assert.equal(await page.evaluate(()=>window.calls),1)
await id('add').click()
assert.equal(await page.evaluate(()=>window.calls),2)
assert.equal(await page.locator('#sharedService option').count(),2)
assert.equal(await id('sharedService').inputValue(),'8080')
assert.equal(await id('ruleName').inputValue(),'<b>updated</b>')
await id('localPort').fill('18080')
await id('commit').click()
assert.equal(await page.locator('#rows tr').count(),2)
assert.equal(await page.locator('#rows .label').nth(1).innerText(),'<b>updated</b>')
await id('toggle').click()
await page.locator('[data-action=edit]').last().click()
await id('ruleName').fill('文件服务')
await id('commit').click()
await page.evaluate(()=>window.failLookup=true)
await id('add').click()
assert.ok((await id('pickerHint').innerText()).includes('B 端离线'))
assert.ok(await id('targetPort').isEditable())
await page.locator('#rule [data-dismiss]').click()
await page.evaluate(()=>window.failLookup=false)
await add('临时服务',15173,9000)
assert.ok((await id('ruleError').innerText()).includes('15173'))
await id('localPort').fill('19000')
await id('commit').click()
await page.locator('[data-action=toggle]').last().click()
await page.locator('[data-action=edit]').last().click()
await id('ruleName').fill('预览服务')
await id('commit').click()
await id('save').click()
await page.evaluate(()=>{document.querySelector('#toast').hidden=true;document.activeElement.blur()})
await page.mouse.move(0,0)
await page.waitForTimeout(200)
await shot('mapped')
await id('toggle').click()
await page.mouse.move(0,0)
await page.waitForTimeout(200)
await shot('active')
await id('toggle').click()
await page.locator('[data-action=delete]').last().click()
await id('removeOk').click()
assert.equal(await page.locator('#rows tr').count(),2)
for(const [width,height] of [[860,630],[650,520],[360,740]]){
 await page.setViewportSize({width,height})
 await shot('home'+width)
 assert.ok(await page.evaluate(()=>document.body.scrollWidth<=innerWidth))
}
}finally {await browser.close()}
}
main().catch(e=>{console.error(e);process.exitCode=1})
