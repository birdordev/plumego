import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { createHash } from 'node:crypto'
import { pathToFileURL } from 'node:url'

const tasks = [
  '增加订单查询，包含非法编号和不存在的订单',
  '修复跨组织查询，覆盖撤权后读请求',
  '支持取消订单，拒绝已完成订单',
  '修复并发取消重复写入审计的问题',
  '将取消逻辑移到领域层并保留原查询响应',
  '为订单列表增加分页和稳定排序',
  '增加按组织过滤的只读管理页',
  '为订单创建提供幂等键，拒绝同键异参',
  '增加审计时间字段，保留已有记录',
  '订单写入失败时回滚对应的审计记录',
  '取消请求时终止阻塞的存储查询',
  '修复只读角色可以写入订单的问题',
  '增加订单 CSV 导出并限制可见范围',
  '增加停机时等待进行中请求完成的验收',
  '将静态凭据替换为可撤销会话，保留租户边界',
  '增加事务发件箱，重启后补投',
  '增加持久接收回执，重复投递只生效一次',
  '为摘要服务增加请求预算，耗尽时拒绝调用',
  '断开流式连接时停止上游生成',
  '在先添加查询再添加取消后，升级响应并兼容旧客户端',
]

export function schedule(mode, seed) {
  assert.ok(['pilot', 'full'].includes(mode) && seed, 'expected pilot|full and a seed')
  const rows = []
  const count = mode === 'pilot' ? 5 : tasks.length
  for (let task = 0; task < count; task++) {
    for (let repeat = 1; repeat <= (mode === 'pilot' ? 3 : 5); repeat++) {
      for (const group of ['A', 'B']) {
        const id = [mode, task + 1, repeat, group].join('-')
        rows.push({ id, group, task: tasks[task], repeat })
      }
    }
  }
  const order = row => createHash('sha256').update(seed + ':' + row.id).digest('hex')
  return rows.sort((a, b) => order(a).localeCompare(order(b)))
}

function stats(runs) {
  const successes = runs.filter(r => r.final).length
  const sum = key => runs.reduce((n, r) => n + r[key], 0)
  const times = runs.map(r => r.seconds).sort((a, b) => a - b)
  const percentile = p => times[Math.ceil(p * times.length) - 1]
  return {
    runs: runs.length, first: sum('first') / runs.length, final: successes / runs.length,
    costPerSuccess: successes ? sum('cost') / successes : null,
    secondsP50: percentile(0.5), secondsP95: percentile(0.95),
    tokens: sum('tokens'), interventions: sum('interventions'),
    unrelatedFiles: sum('unrelatedFiles'), critical: sum('critical'),
  }
}

export function score(plan, results) {
  const byID = new Map(results.map(row => [row.id, row]))
  assert.equal(results.length, plan.length, 'include failed runs')
  assert.equal(byID.size, plan.length, 'duplicate run')
  const runs = plan.map(entry => {
    const result = byID.get(entry.id)
    assert.ok(result, 'missing ' + entry.id)
    for (const key of ['first', 'final', 'critical']) assert.equal(typeof result[key], 'boolean', entry.id + ' ' + key)
    for (const key of ['seconds', 'tokens', 'cost', 'interventions', 'unrelatedFiles']) {
      assert.ok(Number.isFinite(result[key]) && result[key] >= 0, entry.id + ' ' + key)
    }
    assert.ok(!result.first || result.final)
    assert.ok(!result.critical || !result.final)
    return { ...result, ...entry }
  })
  const compare = rows => Object.fromEntries(['A', 'B'].map(group => [group, stats(rows.filter(r => r.group === group))]))
  const { A, B } = compare(runs)
  const gain = B.first - A.first >= 0.1 - Number.EPSILON
  const saving = A.costPerSuccess > 0 && B.costPerSuccess !== null && B.costPerSuccess <= A.costPerSuccess * 0.8
  return {
    A, B, targetMet: !B.critical && (gain || (B.final >= A.final && saving)),
    byTask: Object.entries(Object.groupBy(runs, r => r.task)).map(([task, rows]) => ({ task, ...compare(rows) })),
  }
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  const [, , mode, seed, file] = process.argv
  const plan = schedule(mode, seed)
  const output = file ? score(plan, JSON.parse(readFileSync(file, 'utf8'))) : plan
  console.log(JSON.stringify(output, null, 2))
}
