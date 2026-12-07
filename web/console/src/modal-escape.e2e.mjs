// Real native dialog cancellation and React handlers in Chromium and WebKit.
import { test } from "node:test"
import assert from "node:assert/strict"
import { spawn } from "node:child_process"
import { existsSync, writeFileSync, unlinkSync } from "node:fs"
import { fileURLToPath } from "node:url"
import { resolve } from "node:path"
import { once } from "node:events"

const root = fileURLToPath(new URL("../../", import.meta.url))
const fixture = resolve(root, "console/modal-escape-fixture.html")
const entry = resolve(root, "console/modal-escape-fixture.tsx")

test("modal Escape consumes the native default and preserves cancellation ownership", async () => {
  const { chromium, webkit } = await import(process.env.PLAYWRIGHT_MODULE || "playwright")
  assert.ok(!existsSync(fixture) && !existsSync(entry))
  let vite
  const browsers = []
  try {
    writeFileSync(fixture, '<!doctype html><div id="session-state-filter-slot"></div><div id="root"></div><script type="module" src="/modal-escape-fixture.tsx"></script>')
    writeFileSync(entry, `
import React from 'react';import {createRoot} from 'react-dom/client';
import {bindModalEscape} from './src/modal-escape';
import {FleetSessionList} from './src/cloud/FleetSessionList';
import {PasteField} from './src/pages/terminal/PasteField';
import {CompleteWorkDialog} from './src/pages/work/CompleteWorkDialog';
import {WorkV2Page} from './src/pages/work/WorkV2';
import {openNewWorkItem} from './src/pages/work/new-item';
import {BotCreate} from './src/project-assistants/BotCreate';
import {CopilotDockView} from './src/realtime/CopilotDockView';
import {fixtureSource} from './src/project-assistants/fixtures';
import {words as projectAssistantWords} from './src/project-assistants/words';
import './src/project-assistants/styles.css';
import './src/pages/terminal/terminal.css';
import './src/pages/work/work.css';
import {bootCatalog} from './src/catalog';import {loadStrings} from './src/session/fleet-bridge';
import './src/legacy/tokens.css';import './src/legacy/base.css';import './src/legacy/shell.css';import './src/legacy/list.css';import './src/legacy/pages.css';import './src/shell.css';
localStorage.setItem('ui_language',new URLSearchParams(location.search).get('lang')||'en');
await bootCatalog(tag=>'/catalogs/'+tag+'.json');await loadStrings(async()=>({}));
window.unbind=new URLSearchParams(location.search).has('control')?()=>{}:bindModalEscape(window);window.cancelCount=0;window.closeCount=0;
window.addEventListener('keydown',e=>{window.lastKey=e},{capture:true});
window.addEventListener('cancel',e=>{if(e.target.id==='native')window.cancelCount++},{capture:true});
window.addEventListener('close',e=>{if(e.target.id==='native')window.closeCount++},{capture:true});
const machines=['alpha','beta'].map(id=>({id,name:id,platform:'Linux',freshness:'current'}));
const source={subscribe:()=>()=>{},readMachine:async()=>({kind:'ready',complete:true,observedAt:Date.now(),rows:[]}),readMachinePresentations:async()=>[]};
const botSources=[fixtureSource()];const currentBots=()=>botSources;
function Examples(){
const [busy,setBusy]=React.useState(false);
const [paste,setPaste]=React.useState(false);
const [complete,setComplete]=React.useState(false);
const [bot,setBot]=React.useState(false);
return <>
<CopilotDockView/>
<button id="native-open" onClick={()=>document.getElementById('native').showModal()}>Native</button>
<dialog id="native"><input id="native-input"/><button id="nested-open" onClick={()=>{document.getElementById('nested').hidden=false}}>Picker</button>
<div id="nested" hidden onKeyDown={e=>{if(e.key==='Escape'){e.preventDefault();e.stopPropagation();e.currentTarget.hidden=true;document.getElementById('nested-open').focus()}}}><button id="nested-choice">Choice</button></div></dialog>
<button id="busy-open" onClick={()=>{setBusy(true);document.getElementById('busy').showModal()}}>Busy</button>
<dialog id="busy" onCancel={e=>{if(busy)e.preventDefault()}}><button id="finish" onClick={()=>setBusy(false)}>Finish</button></dialog>
<button id="paste-open" onClick={()=>setPaste(true)}>Paste</button>
{paste&&<PasteField available send={()=>{throw Error('unexpected send')}} close={()=>setPaste(false)}/>}
<button id="board-open" onClick={()=>openNewWorkItem()}>New work</button>
<WorkV2Page shown={false}/>
<button id="complete-open" onClick={()=>setComplete(true)}>Complete work</button>
{complete&&<CompleteWorkDialog item={{id:'fixture',title:'Example'}} busy={false} failure="" onConfirm={()=>{throw Error('unexpected completion')}} onCancel={()=>setComplete(false)}/>}
<button id="bot-open" onClick={()=>setBot(true)}>New Bot fixture</button>
{bot&&<div className="project-assistants pa-shell" style={{position:'fixed',inset:0}}><BotCreate sources={botSources} machineNames={new Map()} current={currentBots} onClose={()=>setBot(false)} onCreated={()=>{throw Error('unexpected Bot creation')}} w={projectAssistantWords(localStorage.getItem('ui_language'))}/></div>}
<button id="custom-open" onClick={()=>{document.getElementById('custom').hidden=false;document.getElementById('custom-input').focus()}}>Custom</button>
<div id="custom" role="dialog" aria-modal="true" hidden onKeyDown={e=>{if(e.key==='Escape')e.currentTarget.hidden=true}}><input id="custom-input"/></div>
<input id="outside"/>
<FleetSessionList machines={machines} source={source} target={null} filter="" onFilter={()=>{}} onOpen={()=>{}} onConnection={()=>{}} onMachineAction={()=>{}} onCloseRequest={()=>{}} onArchiveRequest={()=>{}}/>
</>}
createRoot(document.getElementById('root')).render(<Examples/>);
`)
    vite = spawn(process.execPath, [resolve(root, "node_modules/vite/bin/vite.js"), "--host", "127.0.0.1", "--port", "0"],
      { cwd: resolve(root, "console"), stdio: ["ignore", "pipe", "pipe"] })
    const origin = await new Promise((yes, no) => {
      let output = ""
      const timer = setTimeout(() => no(new Error("Vite startup timed out")), 20000)
      vite.stdout.on("data", data => { output += data; const match = output.match(/http:\/\/127\.0\.0\.1:\d+/); if (match) { clearTimeout(timer); yes(match[0]) } })
      vite.stderr.on("data", data => process.stderr.write(data))
      vite.once("exit", code => { clearTimeout(timer); no(new Error("Vite exited: " + code)) })
    })
    for (const engine of [chromium, webkit]) {
      const browser = await engine.launch({ headless: true, ...(engine === chromium ? {
        executablePath: process.env.CHROME || "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome" } : {}) })
      browsers.push(browser)
      for (const lang of ["en", "zh-Hant"]) {
        const page = await browser.newPage()
        const errors = []
        page.on("pageerror", error => errors.push(String(error)))
        await page.route("**/v1/**", route => route.fulfill({ json: {} }))
        await page.addInitScript(() => {
          Object.defineProperty(navigator.mediaDevices, "getUserMedia", {
            value: async () => { throw new DOMException("Fixture microphone unavailable", "NotAllowedError") },
          })
        })
        let finishSettings
        const releaseSettings = new Promise(resolve => { finishSettings = resolve })
        await page.route("**/v1/settings/copilot", async route => {
          await releaseSettings
          await route.fulfill({ status: 503, json: {} })
        })
        await page.goto(origin + "/modal-escape-fixture.html?lang=" + lang + (process.env.CLAWDLINE_MODAL_ESCAPE_CONTROL ? '&control=1' : ''))
        await page.locator('#start-go').waitFor()
        const voiceCall = page.locator(".realtime-modal-sheet")
        const callButton = page.locator("#copilot-call")
        await callButton.click()
        try {
          await voiceCall.waitFor({ state: "visible", timeout: 3000 })
          await voiceCall.locator(".realtime-hangup-btn").waitFor()
          await page.mouse.click(4, 4)
          await voiceCall.waitFor({ state: "detached" })
          await page.locator(".copilot-bubble-body").press("Enter")
          await voiceCall.locator(".realtime-hangup-btn").waitFor()
          finishSettings()
          await voiceCall.getByRole("alert").waitFor()
          await page.mouse.click(4, 4)
          await voiceCall.waitFor({ state: "detached" })
          assert.equal(await callButton.isVisible(), true)
        } catch (error) {
          assert.deepEqual(errors, [], "opening or closing the voice call must preserve the React tree")
          throw error
        } finally {
          finishSettings()
        }
        const canceled = () => page.evaluate(() => window.lastKey.defaultPrevented)
        await page.locator('#outside').press('Escape')
        assert.equal(await canceled(), false, 'Escape outside a modal keeps its native behavior')

        await page.locator('#start-go').press('Enter')
        await page.locator('.cloud-all-machine-dialog').waitFor({state:'visible'})
        assert.equal(await page.locator('.cloud-all-machine-dialog').getAttribute('aria-label'), lang === 'en' ? 'Start it on which machine?' : '要開在哪一台機器？')
        await page.keyboard.press('Escape')
        await page.locator('.cloud-all-machine-dialog').waitFor({state:'hidden'})
        assert.equal(await canceled(), true, 'the actual machine chooser consumes keydown, not only cancel')
        assert.equal(await page.evaluate(() => document.activeElement.id), 'start-go', engine.name()+' '+lang+' restores the chooser opener')

        await page.locator('#native-open').press('Enter')
        const before = await page.evaluate(() => ({cancel:window.cancelCount,close:window.closeCount}))
        await page.keyboard.press('Escape')
        await page.locator('#native').waitFor({state:'hidden'})
        assert.equal(await canceled(), true)
        await page.waitForFunction(expected => window.closeCount === expected, before.close+1)
        assert.deepEqual(await page.evaluate(() => ({cancel:window.cancelCount,close:window.closeCount})), {cancel:before.cancel+1,close:before.close+1})
        assert.equal(await page.evaluate(() => document.activeElement.id), 'native-open')

        await page.locator('#busy-open').click()
        await page.keyboard.press('Escape')
        assert.equal(await canceled(), true, 'a busy refusal also consumes Escape')
        assert.equal(await page.locator('#busy').isVisible(), true, 'cancel remains vetoable')
        await page.locator('#finish').click()
        await page.keyboard.press('Escape')
        await page.locator('#busy').waitFor({state:'hidden'})

        await page.locator('#native-open').click()
        await page.locator('#nested-open').click()
        await page.locator('#nested-choice').press('Escape')
        assert.equal(await canceled(), true)
        assert.equal(await page.locator('#nested').isVisible(), false)
        assert.equal(await page.locator('#native').isVisible(), true, 'an inner picker owns the first Escape')
        await page.keyboard.press('Escape')
        await page.locator('#native').waitFor({state:'hidden'})

        const paste = page.locator('.terminal-paste-field')
        await page.locator('#paste-open').click()
        await paste.waitFor({state:'visible'})
        await paste.locator('textarea').fill('A draft that would be lost')
        await page.mouse.click(4, 4)
        assert.equal(await paste.locator('textarea').inputValue(), 'A draft that would be lost')
        await paste.locator('textarea').fill('')
        await page.mouse.click(4, 4)
        await paste.waitFor({state:'detached'})

        const newWork = page.locator('.work-new-modal')
        await page.locator('#board-open').click()
        await newWork.waitFor({state:'visible'})
        await newWork.locator('input.work-input').fill('Keep the Board draft')
        await page.mouse.click(4, 4)
        assert.equal(await newWork.locator('input.work-input').inputValue(), 'Keep the Board draft')
        await newWork.locator('input.work-input').fill('')
        await page.mouse.click(4, 4)
        await newWork.waitFor({state:'detached'})
        await page.locator('#board-open').click()
        await newWork.locator('.work-modal-close').click()
        await newWork.waitFor({state:'detached'})
        await page.locator('#board-open').click()
        await newWork.locator('input.work-input').press('Escape')
        await newWork.waitFor({state:'detached'})

        const complete = page.locator('[aria-labelledby="complete-work-title-fixture"]')
        await page.locator('#complete-open').click()
        await complete.waitFor({state:'visible'})
        await page.mouse.click(4, 4)
        await complete.waitFor({state:'detached'})

        const desktop = page.viewportSize()
        for (const width of [390, desktop.width]) {
          await page.setViewportSize({width, height: 560})
          await page.locator('#bot-open').click()
          const bot = page.getByRole('dialog', {name: lang === 'en' ? 'Create Bot' : '新增 Bot', exact: true})
          const cancelBot = bot.getByRole('button', {name: lang === 'en' ? 'Cancel' : '取消', exact: true})
          await cancelBot.waitFor()
          assert.deepEqual(await bot.evaluate(panel => {
            const body = panel.querySelector('.pa-create-body')
            body.querySelector('details').open = true
            body.scrollTop = body.scrollHeight
            const box = panel.getBoundingClientRect()
            const toolbar = panel.querySelector('header')
            const innerTop = box.top + panel.clientTop
            const hit = document.elementFromPoint(box.left + box.width / 2, innerTop + 2)
            return { scrolled: body.scrollTop > 0, atTop: Math.abs(toolbar.getBoundingClientRect().top - innerTop) <= 1,
              coversTop: toolbar.contains(hit) }
          }), {scrolled: true, atTop: true, coversTop: true}, `${engine.name()} ${width}: Bot content cannot scroll above the close toolbar`)
          await cancelBot.click()
          await bot.waitFor({state: 'detached'})
        }
        await page.setViewportSize(desktop)

        await page.locator('#custom-open').click()
        await page.keyboard.press('Escape')
        assert.equal(await canceled(), true, 'a React sheet that hides during keydown still consumes the key')
        assert.equal(await page.locator('#custom').isVisible(), false)

        await page.locator('#native-open').click()
        assert.equal(await page.locator('#native').isVisible(), true)
        assert.equal(await page.locator('#native-input').evaluate(el => {
          const event=new KeyboardEvent('keydown',{key:'Escape',bubbles:true,cancelable:true,isComposing:true});el.dispatchEvent(event);return event.defaultPrevented
        }), false, 'IME composition is left alone')
        if (!await page.locator('#native').isVisible()) await page.locator('#native-open').press('Enter')
        assert.equal(await page.locator('#native-input').evaluate(el => {
          Object.defineProperty(document,'fullscreenElement',{configurable:true,value:document.body})
          const event=new KeyboardEvent('keydown',{key:'Escape',bubbles:true,cancelable:true});el.dispatchEvent(event)
          delete document.fullscreenElement;return event.defaultPrevented
        }), false, 'the native fullscreen exit keeps Escape')
        if (!await page.locator('#native').isVisible()) await page.locator('#native-open').press('Enter')
        await page.evaluate(() => window.unbind())
        await page.keyboard.press('Escape')
        assert.equal(await canceled(), false, 'cleanup removes the shared handler')
        assert.deepEqual(errors, [])
        console.log(engine.name(), lang, 'machine chooser, native, busy, nested, React, IME and fullscreen paths passed')
        await page.close()
      }
    }
  } finally {
    for (const browser of browsers) await browser.close()
    if (vite && vite.exitCode === null) { vite.kill(); await once(vite, "exit") }
    for (const path of [fixture, entry]) if (existsSync(path)) unlinkSync(path)
  }
})
