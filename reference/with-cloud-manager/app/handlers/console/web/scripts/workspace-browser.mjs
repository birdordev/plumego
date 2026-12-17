import { readFileSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { pathToFileURL } from 'node:url'
import { randomUUID } from 'node:crypto'
import { runBrowserDownload } from './workspace-browser-download.mjs'
import { runBrowserUpload } from './workspace-browser-upload.mjs'
import { createServer } from 'vite'

const [modulePath, api, dir, action, source] = process.argv.slice(2)
const batches = {
  copy: 'Copy 2 selected files',
  move: 'Move selected (2)',
  rename: 'Rename selected (2)',
  trash: 'Request recycling for 2 files',
}
const batch = Object.hasOwn(batches, action)
if (!/^http:\/\/127\.0\.0\.1:\d+$/.test(api) || (!batch && !['archive', 'extract', 'upload', 'download'].includes(action))) {
  throw new Error('Expected a loopback test API and a workspace operation')
}
const { chromium } = await import(pathToFileURL(modulePath).href)
const token = readFileSync(0, 'utf8')
const connector = '/v1/tenants/tenant/projects/project/local-connectors/site'

// 只替换入口以隔离测试身份。目录、密钥协商、分段传输和审批申请都走真实客户端。
const entry = `
  import { createRoot } from 'react-dom/client'
  import { loadConsoleLocale } from '@/shared/i18n/runtime'
  import { setSession } from '@/features/session/store'
  import '@/app/styles.css'
  await loadConsoleLocale()
  setSession({ profile: { tenant: 'tenant', principal: 'admin', csrf: location.search.includes('new-session') ? '${randomUUID()}' : '${randomUUID()}' },
    project: { id: 'project', role: 'admin' } })
  const { WorkspaceFilesPanel } = await import('@/features/local-runtime/files/WorkspaceFilesPanel')
  createRoot(document.body.appendChild(document.createElement('div'))).render(
    <WorkspaceFilesPanel connector="${connector}" canManage={true} />)
`
const server = await createServer({
  cacheDir: join(dir, 'vite'),
  server: { host: '127.0.0.1', port: 0, proxy: { [connector]: api,
    '/v1/tenants/tenant/projects/project/file-workspace-upload-quota': api } },
  plugins: [{ name: 'workspace-browser', enforce: 'pre', load(id) {
    if (id.endsWith('/src/main.tsx')) return entry
  } }],
})
let browser
try {
  await server.listen()
  const base = server.resolvedUrls.local[0]
  browser = await chromium.launch({ channel: 'chrome', headless: true })
  if (action === 'upload') await runBrowserUpload(browser, base, connector, token, dir)
  else if (action === 'download') await runBrowserDownload(browser, base, connector, token, dir, source)
  else await runFileAction(browser, base)
} finally {
  try {
    await browser?.close()
  } finally {
    await server.close()
  }
}

async function runFileAction(browser, base) {
  const page = await browser.newPage()
  page.setDefaultTimeout(30_000)
  const failures = []
  page.on('pageerror', (error) => failures.push(error.name))
  page.on('response', (response) => {
    if (response.status() >= 400) failures.push('HTTP ' + response.status())
  })
  await page.route(new URL(connector, base).href + '/**', (route) => route.continue({
    headers: { ...route.request().headers(), authorization: 'Bearer ' + token },
  }))
  await page.addInitScript(() => Object.defineProperty(window, 'showSaveFilePicker', { value: undefined }))
  const button = (name) => page.getByRole('button', { name, exact: true })
  const select = (name) => page.getByRole('checkbox', { name: 'Select ' + name, exact: true }).check()
  const connectorError = page.getByRole('alert')
  try {
    await page.goto(base + '?lang=en')
    if (action !== 'extract') {
      await select('a.txt')
      await button('Next page').click()
      await select('末页.bin')
    }
    if (batch) {
      await button(batches[action]).click()
      if (action === 'rename') {
        for (const name of ['a.txt', '末页.bin']) {
          await page.getByLabel('New name for ' + name).fill('new-' + name)
        }
      } else if (action !== 'trash') {
        await page.getByLabel('Destination directory').fill('html')
      }
    } else if (action === 'archive') {
      await button('Download 2 files as ZIP').click()
      const download = page.waitForEvent('download')
      await button('Start download').click()
      await (await download).saveAs(join(dir, 'download.zip'))
      await button('Close download').click()
      await select('末页.bin')
      await button('Previous page').click()
      await select('a.txt')
      await button('Create archive').click()
      await page.getByLabel('New archive path').fill('batch.zip')
    } else {
      await select('batch.zip')
      await button('Extract archive').click()
      await page.getByLabel('New directory path').fill('restored')
    }
    await button('Verify selected files').click()
    await button('Submit for approval').click()
    const pattern = /\b[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}\b/g
    const receipt = page.getByRole('status').filter({ hasText: batch ? 'Submitted 2 requests' : 'Sent for approval' })
    await receipt.waitFor()
    const result = batch ? await receipt.locator('..').innerText() : await receipt.innerText()
    const ids = result.match(pattern) ?? []
    if (ids.length !== (batch ? 2 : 1) || new Set(ids).size !== ids.length || failures.length) {
      throw new Error('Unexpected browser result')
    }
    writeFileSync(join(dir, 'operation'), ids.join('\n'), { mode: 0o600 })
  } catch (error) {
    console.error('Workspace browser errors', failures, await connectorError.allTextContents())
    throw error
  }
}
