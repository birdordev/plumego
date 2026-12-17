import assert from 'node:assert/strict'
import { readFileSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'

export async function runBrowserDownload(browser, base, connector, token, dir, source) {
  const context = await browser.newContext({ acceptDownloads: true })
  context.setDefaultTimeout(15000)
  const chunk = 131072
  const reads = []
  const streamReads = []
  let interrupt = true
  let release
  let timedOut = false
  const refilled = new Promise((resolve) => { release = resolve })
  await context.route(new URL(connector, base).href + '/**', async (route) => {
    const request = route.request()
    if (request.method() === 'POST' && request.url().endsWith('/requests')) {
      const { action, path, offset, revision } = request.postDataJSON()
      if (action === 'range' && path === 'b.bin') {
        streamReads.push(offset)
        // 续传从第 2 段开始，扣住窗口尾段，等待首段提交触发补位。
        if (!interrupt && offset === 6 * chunk) release()
        if (!interrupt && offset === 5 * chunk) {
          const timer = setTimeout(() => { timedOut = true; release() }, 12000)
          try { await refilled } finally { clearTimeout(timer) }
        }
        if (interrupt && offset >= 2 * chunk) return route.fulfill({ status: 429, json: {} })
      } else if (action === 'range') {
        reads.push([offset, Boolean(revision)])
        if (reads.length === 2) return route.fulfill({ status: 429, json: {} })
      }
    }
    await route.continue({ headers: { ...request.headers(), authorization: 'Bearer ' + token } })
  })
  let page = await context.newPage()
  const button = (name) => page.getByRole('button', { name, exact: true })
  const save = async (name) => {
    const link = page.getByRole('link', { name: 'Save file' })
    await link.waitFor()
    const result = page.waitForEvent('download')
    await link.click()
    await (await result).saveAs(join(dir, name))
  }
  const select = async () => {
    await page.getByRole('row').filter({ hasText: 'a.bin' }).getByRole('button', { name: 'Download', exact: true }).click()
  }
  try {
    await page.goto(base + '?lang=en')
    await select()
    await button('Start download').click()
    await page.getByRole('alert').waitFor()
    assert.deepEqual(reads, [[0, false], [chunk, true]])
    const next = await context.newPage()
    await page.close()
    page = next
    await page.goto(base + '?lang=en')
    await button('Saved downloads').click()
    const progress = page.getByRole('progressbar', { name: 'a.bin' })
    await progress.waitFor()
    assert.equal(await progress.getAttribute('value'), String(chunk))
    await button('Resume download').click()
    await button('Saved downloads').click()
    await button('Resume download').click()
    await save('original.bin')
    assert.deepEqual(reads.slice(2), [[chunk, true]])
    await button('Close download').click()

    // 仅替换由 Go 测试创建并已完整读回的临时源文件。
    const original = readFileSync(join(dir, 'original.bin'))
    assert.ok(original.equals(readFileSync(source)))
    writeFileSync(source, Buffer.alloc(original.length, 98))
    await select()
    await button('Resume download').click()
    await page.getByText('The site could not read this file version.', { exact: false }).waitFor()
    assert.equal(await page.getByRole('link', { name: 'Save file' }).count(), 0)
    assert.deepEqual(reads.slice(3), [[0, true]])
    await button('Restart from beginning').click()
    await save('updated.bin')
    assert.deepEqual(reads.slice(4), [[0, false], [chunk, true]])
    await button('Close download').click()

    // 用浏览器私有文件系统代替原生文件选择窗口，保留真实的写入与中止语义。
    await page.evaluate(async () => {
      const root = await navigator.storage.getDirectory()
      const file = await root.getFileHandle('existing.bin', { create: true })
      const writer = await file.createWritable()
      await writer.write('previous')
      await writer.close()
      window.showSaveFilePicker = async () => file
    })
    await page.getByRole('row').filter({ hasText: 'b.bin' }).getByRole('button', { name: 'Download', exact: true }).click()
    await button('Choose destination and download').click()
    await page.getByRole('alert').waitFor()
    const verified = page.getByRole('progressbar', { name: 'Verified download progress' })
    assert.equal(await verified.getAttribute('value'), String(2 * chunk))
    await button('Close download').click()
    await page.getByRole('row').filter({ hasText: 'b.bin' }).getByRole('button', { name: 'Download', exact: true }).click()
    await button('Resume download').click()
    await page.getByRole('alert').waitFor()
    assert.deepEqual(streamReads.filter((offset) => offset < 2 * chunk), [0, chunk])
    assert.equal(streamReads.filter((offset) => offset === 2 * chunk).length, 2)
    assert.equal(await page.evaluate(async () => {
      const file = await (await navigator.storage.getDirectory()).getFileHandle('existing.bin')
      return (await file.getFile()).text()
    }), 'previous')

    interrupt = false
    const prior = streamReads.length
    await button('Resume download').click()
    const saved = page.getByText('Download saved.', { exact: true })
    await saved.or(page.getByRole('alert')).first().waitFor({ timeout: 450000 })
    assert.ok(await saved.isVisible())
    assert.equal(timedOut, false)
    assert.deepEqual(streamReads.slice(prior).sort((a, b) => a - b),
      Array.from({ length: 511 }, (_, index) => (index + 2) * chunk))
    const result = page.waitForEvent('download')
    await page.evaluate(async () => {
      const file = await (await navigator.storage.getDirectory()).getFileHandle('existing.bin')
      const link = document.createElement('a')
      link.href = URL.createObjectURL(await file.getFile())
      link.download = 'stream.bin'
      link.click()
    })
    await (await result).saveAs(join(dir, 'stream.bin'))
    await button('Close download').click()
    await button('Saved downloads').click()
    await progress.waitFor()
    assert.equal(await page.getByRole('progressbar', { name: 'b.bin' }).count(), 0)
    // 仅保留 a.bin 的两段和一条索引。
    assert.deepEqual(await page.evaluate(async () => {
      const read = (request) => new Promise((resolve, reject) => {
        request.onsuccess = () => resolve(request.result)
        request.onerror = () => reject(request.error)
      })
      const db = await read(indexedDB.open('plumego-workspace-downloads'))
      try {
        const tx = db.transaction(['parts', 'transfers'])
        return await Promise.all(['parts', 'transfers'].map((key) => read(tx.objectStore(key).count())))
      } finally {
        db.close()
      }
    }), [2, 1])
  } catch (error) {
    console.error('Download errors', reads, streamReads.length, streamReads.slice(-4), await page.getByRole('alert').allTextContents())
    throw error
  } finally {
    await context.close()
  }
}
