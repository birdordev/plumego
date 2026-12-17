import assert from 'node:assert/strict'
import { writeFileSync } from 'node:fs'
import { join } from 'node:path'

export async function runBrowserUpload(browser, base, connector, token, dir) {
  const context = await browser.newContext()
  context.setDefaultTimeout(12000)
  const chunk = 131072
  const large = { name: 'large.bin', mimeType: 'application/octet-stream', buffer: Buffer.alloc(2 * chunk + 17, 97) }
  const small = { ...large, name: 'small.bin', buffer: Buffer.from([0, 1, 255]) }
  const offsets = []
  const discarded = new Set()
  let interrupted = false
  let lostResponse
  let confirmed = false
  await context.route(new URL(connector, base).href + '/**', async (route) => {
    const request = route.request()
    const headers = { ...request.headers(), authorization: 'Bearer ' + token }
    if (request.method() === 'DELETE' && request.url().includes('/uploads/')) {
      const response = await route.fetch({ headers })
      assert.equal(response.ok(), true)
      const url = new URL(request.url())
      assert.match(url.searchParams.get('checkpoint'), /^3@/)
      url.search = ''
      const check = await route.fetch({ url: url.href, headers, method: 'GET' })
      assert.equal(check.status(), 404)
      discarded.add(request.url())
      return route.fulfill({ response })
    }
    if (request.method() === 'GET' && request.url() === lostResponse && !interrupted) confirmed = true
    if (request.method() === 'PUT' && request.url().includes('/uploads/')) {
      const { offset } = request.postDataJSON()
      offsets.push(offset)
      if (!lostResponse && offset === 0 && request.postDataJSON().sealed.data.length > chunk) {
        lostResponse = request.url()
        const response = await route.fetch({ headers })
        assert.equal(response.ok(), true)
        return route.fulfill({ status: 502, json: {} })
      }
      if (offset === chunk && !interrupted) {
        interrupted = true
        // 第二段已写入，但浏览器没有拿到成功回执。
        const response = await route.fetch({ headers })
        assert.equal(response.ok(), true)
        return route.fulfill({ status: 429, json: {} })
      }
    }
    return route.continue({ headers })
  })
  await context.route(new URL('/v1/tenants/tenant/projects/project/file-workspace-upload-quota', base).href + '**',
    (route) => route.continue({ headers: { ...route.request().headers(), authorization: 'Bearer ' + token } }))
  let page = await context.newPage()
  const button = (name) => page.getByRole('button', { name, exact: true })
  const upload = async (files) => {
    await page.getByLabel('Choose files').setInputFiles(files)
    await button('Start encrypted upload').click()
  }
  const open = async () => {
    await page.goto(base + '?lang=en')
    await button('Saved uploads').click()
  }
  try {
    await open()
    await button('Upload multiple files').click()
    await upload([{ ...small, name: 'discard-a.bin' }, { ...small, name: 'discard-b.bin' }])
    await page.getByText('Transferred. Ready to submit for approval.').nth(1).waitFor()
    await button('Close upload').click()
    await button('Select completed uploads').click()
    const discard = button('Discard selected uploads (2)')
    page.once('dialog', (dialog) => dialog.dismiss())
    await discard.click()
    page.once('dialog', async (dialog) => {
      assert.match(dialog.message(), /discard-a\.bin/)
      assert.match(dialog.message(), /discard-b\.bin/)
      await dialog.accept()
    })
    await discard.click()
    await page.getByText('Discarded upload', { exact: false }).nth(1).waitFor()
    await open()
    await page.getByText('No saved uploads in this workspace.').waitFor()
    assert.equal(discarded.size, 2)
    assert.deepEqual(offsets.splice(0), [0, 0])
    await button('Upload multiple files').click()
    await upload([large, small])
    await page.getByText('Batch paused.', { exact: false }).waitFor()
    const next = await context.newPage()
    await page.close()
    page = next
    await open()
    const progress = page.getByRole('progressbar', { name: 'Encrypted upload progress for large.bin' })
    await progress.waitFor()
    assert.equal(await progress.getAttribute('value'), String(2 * chunk))
    await page.getByText('Queued for transfer.', { exact: false }).waitFor()
    await button('Project upload quota').click()
    await page.getByText('Queued 1 / 256 · Transferring 1 · Ready to submit 0 · Submitted 0').waitFor()
    const clean = button('Reclaim upload storage')
    page.once('dialog', (dialog) => dialog.dismiss())
    await clean.click()
    page.once('dialog', (dialog) => dialog.accept())
    await clean.click()
    await page.getByText('Removed 1 expired records and 0 encrypted parts from finished operations.').waitFor()
    await page.getByText('Expired records 0', { exact: false }).waitFor()
    assert.equal(await clean.isDisabled(), true)
    await button('Project upload quota').click()
    await button('Refresh upload progress').click()
    await button('Select unfinished uploads').click()
    await button('Resume selected uploads (2)').click()
    await upload([{ ...large, buffer: Buffer.alloc(large.buffer.length, 98) }, small])
    await page.getByText('Select the original file with the same name and contents.').waitFor()
    assert.equal(confirmed, true)
    assert.deepEqual(offsets, [0, chunk])
    // 更换浏览器会话密钥，同时找回未完成和未开始的草稿。
    const original = page
    page = await context.newPage()
    await page.goto(base + '?lang=en&new-session')
    await button('Saved uploads').click()
    await page.getByText('No saved uploads', { exact: false }).waitFor()
    await button('Recover server drafts').click()
    await page.getByText('Recovered 2 additional uploads.', { exact: false }).waitFor()
    await button('Recover server drafts').click()
    await page.getByText('Recovered 0 additional uploads.', { exact: false }).waitFor()
    const recovered = page.getByRole('progressbar', { name: 'Encrypted upload progress for large.bin' })
    await recovered.waitFor()
    assert.equal(await recovered.getAttribute('value'), String(2 * chunk))
    await page.getByText('Queued for transfer.', { exact: false }).waitFor()
    await button('large.bin').click()
    await page.getByLabel('Choose the original file again').setInputFiles(large)
    await button('Resume upload').click()
    await button('Submit for approval').waitFor()
    assert.deepEqual(offsets, [0, chunk, chunk * 2])
    await button('Close upload').click()
    await button('small.bin').click()
    await page.getByLabel('Choose the original file again').setInputFiles(small)
    await button('Resume upload').click()
    await button('Submit for approval').waitFor()
    assert.deepEqual(offsets, [0, chunk, chunk * 2, 0])
    await page.close()
    page = original
    await upload([small, large])
    await page.getByText('Transferred. Ready to submit for approval.').nth(1).waitFor()
    assert.deepEqual(offsets, [0, chunk, chunk * 2, 0])
    await button('Close upload').click()
    await page.getByText('Transferred. Ready to submit for approval.', { exact: false }).nth(1).waitFor()
    await button('Select completed uploads').click()
    await button('Submit selected uploads (2)').click()
    const receipts = page.getByRole('list', { name: 'Submitted uploads' })
    await receipts.getByRole('listitem').nth(1).waitFor()
    const ids = (await receipts.innerText()).match(/\b[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}\b/g) ?? []
    assert.equal(ids.length, 2)
    assert.equal(new Set(ids).size, 2)
    writeFileSync(join(dir, 'operation'), ids.join('\n'), { mode: 0o600 })
  } catch (error) {
    console.error('Upload errors', offsets, await page.getByRole('alert').allTextContents())
    throw error
  } finally {
    await context.close()
  }
}
