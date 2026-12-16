import { useEffect, useRef, useState } from 'react'
import './TimeSeriesChart.css'

type Point = { at: string; value: number; measured?: number }
type Props = {
  points: Point[]; step: number; seconds: number; measure: string; floor?: number; endAt?: number
  format: (value: number) => string; tick: (value: number) => string
  pointLabel: string; describe: (point: Point) => string
}

export function TimeSeriesChart({ points, step, seconds, measure, floor = .001, endAt, format, tick, pointLabel, describe }: Props) {
  const canvas = useRef<HTMLCanvasElement>(null)
  const [selected, select] = useState<number>()
  const maximum = Math.max(floor, ...points.map((point) => point.value))
  const end = endAt ?? Math.floor(Date.now() / (step * 1000)) * step * 1000
  const start = end - seconds * 1000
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
      for (const value of points) {
        const at = Date.parse(value.at)
        const x = (at - start) / (end - start) * (width - 4) + 2
        const y = height - 4 - (height - 8) * value.value / maximum
        if (!previous || at - previous > step * 1500) ctx.moveTo(x, y)
        else ctx.lineTo(x, y)
        previous = at
      }
      ctx.stroke()
      for (const value of points) {
        const x = (Date.parse(value.at) - start) / (end - start) * (width - 4) + 2
        const y = height - 4 - (height - 8) * value.value / maximum
        ctx.fillRect(x - 1, y - 1, 2, 2)
      }
    }
    draw()
    const resize = new ResizeObserver(draw)
    resize.observe(node)
    const theme = new MutationObserver(draw)
    theme.observe(document.documentElement, { attributes: true, attributeFilter: ['data-theme'] })
    return () => { resize.disconnect(); theme.disconnect() }
  }, [points, step, measure, start, end, maximum])
  if (points.length === 0) return null
  const index = Math.min(selected ?? points.length - 1, points.length - 1)
  const point = points[index]
  return <>
    <div className="time-series-chart">
      <div className="time-series-scale"><span>{format(maximum)}</span><span>{format(maximum / 2)}</span><span>{format(0)}</span></div>
      <canvas ref={canvas} data-measure={measure} aria-hidden="true" />
      <div className="time-series-ticks"><span>{tick(start)}</span><span>{tick(end)}</span></div>
    </div>
    {points.length > 1 ? <input className="time-series-slider" type="range" min={0} max={points.length - 1} value={index}
      aria-label={pointLabel} aria-valuetext={describe(point)} onChange={(event) => select(Number(event.target.value))} /> : null}
    <output className="minor">{describe(point)}</output>
  </>
}
