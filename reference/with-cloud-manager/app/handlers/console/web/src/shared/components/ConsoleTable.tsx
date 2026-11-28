import { translate } from '../i18n/runtime'
import type { ReactNode } from 'react'

export type TableRow = { key: string; cells: ReactNode[] }

export function ConsoleTable({ columns, rows }: { columns: string[]; rows: TableRow[] }) {
  return (
    <div className="table-scroll" role="region" tabIndex={0} aria-label={translate('ui.results')}>
      <table>
        <thead><tr>{columns.map((label) => <th key={label} scope="col">{label}</th>)}</tr></thead>
        <tbody>{rows.map(({ key, cells }) => (
          <tr key={key}>{cells.map((value, cell) => <td key={cell}>{value ?? '—'}</td>)}</tr>
        ))}</tbody>
      </table>
      {rows.length === 0 && <p className="table-empty">{translate('ui.no_matching_records')}</p>}
    </div>
  )
}
