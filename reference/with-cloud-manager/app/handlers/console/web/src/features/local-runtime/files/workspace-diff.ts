export type WorkspaceChange = { kind: 'added' | 'removed'; line: number; content: string }

const maxComparisonCells = 500_000
const maxComparedLines = 4_000

export function normalizeWorkspaceText(text: string) {
  return text.replace(/\r\n?/gu, '\n')
}

export function workspaceDraftText(original: string, draft: string) {
  const endings = new Set(original.match(/\r\n|\n|\r/gu))
  const ending = endings.size === 1 ? [...endings][0] : '\n'
  return ending === '\n' ? draft : draft.replaceAll('\n', ending)
}

function splitLines(text: string) {
  return text.match(/[^\r\n]*(?:\r\n|\n|\r)|[^\r\n]+$/gu) ?? []
}

export function workspaceTextDiff(original: string, draft: string): WorkspaceChange[] | undefined {
  const before = splitLines(original)
  const after = splitLines(draft)
  let start = 0
  let beforeEnd = before.length
  let afterEnd = after.length
  while (start < beforeEnd && start < afterEnd && before[start] === after[start]) start++
  while (start < beforeEnd && start < afterEnd && before[beforeEnd - 1] === after[afterEnd - 1]) {
    beforeEnd--
    afterEnd--
  }
  const beforeCount = beforeEnd - start
  const afterCount = afterEnd - start
  const columns = afterCount + 1
  const cells = (beforeCount + 1) * columns
  if (beforeCount + afterCount > maxComparedLines || cells > maxComparisonCells) return undefined

  const shared = new Uint16Array(cells)
  for (let row = beforeCount - 1; row >= 0; row--) {
    for (let column = afterCount - 1; column >= 0; column--) {
      const index = row * columns + column
      shared[index] = before[start + row] === after[start + column]
        ? 1 + shared[index + columns + 1]
        : Math.max(shared[index + columns], shared[index + 1])
    }
  }
  const changes: WorkspaceChange[] = []
  let row = 0
  let column = 0
  while (row < beforeCount || column < afterCount) {
    if (row < beforeCount && column < afterCount && before[start + row] === after[start + column]) {
      row++
      column++
    } else if (row < beforeCount && (column === afterCount ||
      shared[(row + 1) * columns + column] >= shared[row * columns + column + 1])) {
      changes.push({ kind: 'removed', line: start + row + 1, content: before[start + row] })
      row++
    } else {
      changes.push({ kind: 'added', line: start + column + 1, content: after[start + column] })
      column++
    }
  }
  return changes
}
