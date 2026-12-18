import assert from 'node:assert/strict'
import { mkdtemp, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { after, test } from 'node:test'
import { createServer } from 'vite'

const location = new URL('https://console.example.test/console?lang=en')
Object.defineProperty(globalThis, 'location', { value: location, configurable: true })
Object.defineProperty(globalThis, 'window', { value: { location }, configurable: true })
after(() => { delete globalThis.location; delete globalThis.window })

const cache = await mkdtemp(join(tmpdir(), 'plumego-connector-preflight-test.'))
import { createElement } from 'react'
import { renderToStaticMarkup } from 'react-dom/server'
let routes, groups, labels, filterQuery, scopedPlan, git, profiles, SitePage
try {
  const server = await createServer({ appType: 'custom', cacheDir: cache, optimizeDeps: { noDiscovery: true },
    server: { middlewareMode: true, ws: false, watch: null } })
  try {
    const { loadConsoleLocale } = await server.ssrLoadModule('/src/shared/i18n/runtime.ts')
    globalThis.document = { documentElement: {} }
    try { await loadConsoleLocale() } finally { delete globalThis.document }
    ;({ routes } = await server.ssrLoadModule('/src/app/routes/registry.ts'))
    ;({ navigationGroups: groups, viewPresentation: labels } = await server.ssrLoadModule('/src/app/workspace/navigation.ts'))
    ;({ filterQuery } = await server.ssrLoadModule('/src/app/workspace/workspace-filters.ts'))
    ;({ scopedPlan } = await server.ssrLoadModule('/src/features/local-runtime/delivery/SubmitPlan.tsx'))
    ;({ default: SitePage } = await server.ssrLoadModule('/src/features/local-runtime/SitePage.tsx'))
    git = await server.ssrLoadModule('/src/features/local-runtime/projects/GitRelease.tsx')
    profiles = await server.ssrLoadModule('/src/features/local-runtime/site-templates.ts')
  } finally { await server.close() }
} finally { await rm(cache, { recursive: true, force: true }) }

test('导航覆盖每个路由且不重复，站点页面只继承连接器', () => {
  const views = groups.flatMap(group => group.views)
  assert.deepEqual(views.sort(), Object.keys(routes).sort())
  const site = views.filter(name => name.startsWith('site-'))
  assert.equal(site.length,16)
  for (const view of site) {
    assert.ok(labels[view].intro && routes[view].title)
    assert.equal(filterQuery(view,new URLSearchParams('connector=a&operation=b&delivery=1')), 'connector=a')
    const html = renderToStaticMarkup(createElement(SitePage, { base:'/project', area:view, project:'test', admin:false, filters:'', commitFilters: String }))
    assert.doesNotMatch(html,/textarea|type="file"/u)
  }
})

test('预览和公网分享必须分别导入，操作不可交叉提交', () => {
  const hash = 'a'.repeat(64)
  const raw = JSON.stringify({id:'op-1', plan:{kind:'site-kiri',action:'share',target:'profile',resource:'demo',
    version:'v1',sha256:hash,artifact_sha256:hash,baseline_sha256:hash,size:300,manifest:'18081',source:'b'.repeat(40)}})
  assert.ok(scopedPlan(raw,undefined,'share'))
  assert.equal(scopedPlan(raw,undefined,'preview'),undefined)
  assert.equal(scopedPlan(raw,'demo'),undefined)
  assert.equal(scopedPlan(raw.replace('18081','65536')),undefined)
})

test('所有 Kiri 模板均可生成，敏感字段按动作隔离', () => {
  const {templates, siteTemplate} = profiles
  assert.equal(new Set(templates).size,14)
  for (const action of templates) {
    const profile = siteTemplate(action,'web-v1','demo','a'.repeat(40),'ubuntu')
    assert.equal(profile.action,action)
    assert.equal(Boolean(profile.link_file), action === 'share')
    assert.equal(Boolean(profile.commit), ['preview','share'].includes(action))
    assert.equal(Boolean(profile.distro), ['machine-create','machine-lease'].includes(action))
    assert.equal(siteTemplate(action,'../demo','demo','a'.repeat(40),'ubuntu'),undefined)
  }
  assert.equal(siteTemplate('preview','test','demo','HEAD','ubuntu'),undefined)
})

test('Git 发布检查提交、制品摘要及长度', () => {
  const raw = {commit:'b'.repeat(40),sha256:'a'.repeat(64),size:2048}
  assert.deepEqual(git.parseRevision(JSON.stringify(raw)),raw)
  assert.equal(git.parseRevision(JSON.stringify({...raw,commit:'main'})),undefined)
  assert.ok(git.matchesRevision(raw,raw))
  assert.ok(!git.matchesRevision(raw,{...raw,size:1024}))
  assert.ok(!git.matchesRevision(raw,{...raw,sha256:'b'.repeat(64)}))
})
