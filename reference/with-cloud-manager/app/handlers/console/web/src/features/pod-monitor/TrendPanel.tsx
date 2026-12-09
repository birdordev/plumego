import { useEffect, useRef, useState } from 'react'
import { requestErrorMessage } from '@/shared/api/requests'
import { translate } from '@/shared/i18n/runtime'
import { readSeries, type Series } from './api'
import { dateTick, memory, milli, ratio, throughput } from './labels'
import { useMonitorRead } from './useMonitorRead'

export const windows = {
  '15m': { label: translate('pod.window_15m'), duration: 900 },
  '1h': { label: translate('pod.window_1h'), duration: 3600 },
  '24h': { label: translate('pod.window_24h'), duration: 86400 },
  '7d': { label: translate('pod.window_7d'), duration: 604800 },
}
export type WindowChoice = keyof typeof windows
type Measure = 'cpu' | 'memory' | 'receive' | 'transmit' | 'throttle'
const metricNames: Record<Measure, string> = {
  cpu: translate('pod.cpu'), memory: translate('pod.memory'), receive: translate('pod.receive'),
  transmit: translate('pod.transmit'), throttle: translate('pod.throttle'),
}

export function TrendPanel({ path, range, onRange, external, uid }: {
  path: string; range: WindowChoice; onRange: (range: WindowChoice) => void; external?: boolean; uid?: string
}) {
  const [measure, setMeasure] = useState<Measure>('cpu')
  const options: Measure[] = external ? ['cpu', 'memory', 'receive', 'transmit', 'throttle'] : ['cpu', 'memory']
  const params = new URLSearchParams({ window: range })
  const remote = Boolean(uid || (measure !== 'cpu' && measure !== 'memory'))
  if (remote) params.set('metric', measure)
  if (uid) params.set('pod', uid)
  const history = useMonitorRead(path + '/series?' + params, readSeries, remote ? 60_000 : 30_000)
  return <section className="pod-panel pod-trend">
    <header className="pod-panel-heading">
      <h2>{translate('pod.trend')}</h2>
      <label>{translate('pod.metric')}<select value={measure} onChange={(event) => {
        const next = options.find((choice) => choice === event.target.value)
        if (next) setMeasure(next)
      }}>
        {options.map((choice) => <option key={choice} value={choice}>{metricNames[choice]}</option>)}
      </select></label>
    </header>
    <div className="pod-periods" aria-label={translate('pod.time_window')}>
      {(Object.keys(windows) as WindowChoice[]).map((choice) => <button key={choice} type="button" aria-pressed={range === choice} onClick={() => onRange(choice)}>{windows[choice].label}</button>)}
    </div>
    {history?.failed ? <p role="alert">{requestErrorMessage(history.error)}</p> : null}
    {!history ? <p role="status">{translate('ui.loading_21bd738e')}</p> : null}
    {history?.data?.points.length ? <Trend data={history.data} measure={measure} range={range} />
      : history?.data ? <p className="pod-no-series">{translate('pod.empty_trend')}</p> : null}
  </section>
}

function Trend({ data, measure, range }: { data: Series; measure: Measure; range: WindowChoice }) {
  const canvas = useRef<HTMLCanvasElement>(null)
  const [selected, select] = useState<number>()
  const values = data.points
  const readValue = (point: Series['points'][number]) => point.value ?? (measure === 'cpu' ? point.cpu_milli : point.memory_bytes)
  const maximum = Math.max(measure === 'throttle' ? 1 : .001, ...values.map(readValue))
  const end = Math.floor(Date.now() / (data.step_seconds * 1000)) * data.step_seconds * 1000
  const start = end - windows[range].duration * 1000
  const format = { cpu: milli, memory, receive: throughput, transmit: throughput, throttle: ratio }[measure]
  useEffect(() => {
    const node = canvas.current
    if (!node) return
    function draw() {
      if (!node) return
      const rect = node.getBoundingClientRect()
      const ratio = Math.min(window.devicePixelRatio || 1, 2)
      const width = Math.max(1, rect.width)
      const height = Math.max(1, rect.height)
      node.width = Math.round(width * ratio)
      node.height = Math.round(height * ratio)
      const ctx = node.getContext('2d')
      if (!ctx) return
      ctx.scale(ratio, ratio)
      const styles = getComputedStyle(node)
      ctx.strokeStyle = styles.borderColor
      ctx.beginPath()
      for (const position of [4, height / 2, height - 4]) { ctx.moveTo(0, position); ctx.lineTo(width, position) }
      ctx.stroke()
      ctx.strokeStyle = styles.color
      ctx.fillStyle = ctx.strokeStyle
      ctx.lineWidth = 2
      ctx.beginPath()
      let previous = 0
      for (const value of values) {
        const at = Date.parse(value.at)
        const x = (at - start) / (end - start) * (width - 4) + 2
        const y = height - 4 - (height - 8) * readValue(value) / maximum
        if (!previous || at - previous > data.step_seconds * 1500) ctx.moveTo(x, y)
        else ctx.lineTo(x, y)
        previous = at
      }
      ctx.stroke()
      for (const value of values) {
        const x = (Date.parse(value.at) - start) / (end - start) * (width - 4) + 2
        const y = height - 4 - (height - 8) * readValue(value) / maximum
        ctx.fillRect(x - 1, y - 1, 2, 2)
      }
    }
    draw()
    const resize = new ResizeObserver(draw)
    resize.observe(node)
    const theme = new MutationObserver(draw)
    theme.observe(document.documentElement, { attributes: true, attributeFilter: ['data-theme'] })
    return () => { resize.disconnect(); theme.disconnect() }
  }, [values, data.step_seconds, measure, start, end, maximum])
  const point = values[Math.min(selected ?? values.length - 1, values.length - 1)]
  return <>
    <div className="pod-chart">
      <div className="pod-chart-scale"><span>{format(maximum)}</span><span>{format(maximum / 2)}</span><span>{format(0)}</span></div>
      <canvas ref={canvas} data-measure={measure} aria-hidden="true" />
      <div className="pod-chart-times"><span>{dateTick(start)}</span><span>{dateTick(end)}</span></div>
    </div>
    {values.length > 1 ? <input className="pod-chart-slider" type="range" min={0} max={values.length - 1}
      value={Math.min(selected ?? values.length - 1, values.length - 1)}
      aria-label={translate('pod.chart_point')}
      aria-valuetext={point.measured ? translate('pod.chart_value', dateTick(Date.parse(point.at)), format(readValue(point)), point.measured) : translate('pod.chart_value_remote', dateTick(Date.parse(point.at)), format(readValue(point)))}
      onChange={(event) => select(Number(event.target.value))} /> : null}
    <output className="minor">{point.measured ? translate('pod.chart_value', dateTick(Date.parse(point.at)), format(readValue(point)), point.measured) : translate('pod.chart_value_remote', dateTick(Date.parse(point.at)), format(readValue(point)))}</output>
  </>
}
