import ts from 'typescript'

const han = /\p{Script=Han}/u
const letter = /\p{L}/u
const cjkPunctuation = /[、。〈〉《》「」『』【】！（），：；？]/u
const textAttributes = new Set([
  'alt', 'aria-description', 'aria-label', 'aria-roledescription', 'aria-valuetext', 'caption',
  'description', 'emptyText', 'heading', 'help', 'hint', 'label', 'message', 'placeholder', 'title',
])

function isNamedLiteral(node) {
  const parent = node.parent
  return parent.name === node || parent.moduleSpecifier === node || ts.isLiteralTypeNode(parent) ||
    ts.isComputedPropertyName(parent) || (ts.isElementAccessExpression(parent) && parent.argumentExpression === node)
}

function isInlineJsxCopy(node) {
  if (ts.isJsxText(node)) return letter.test(node.text)
  if (!ts.isStringLiteralLike(node) || !letter.test(node.text)) return false

  let parent = node.parent
  while (ts.isParenthesizedExpression(parent) || ts.isJsxExpression(parent)) parent = parent.parent
  if (ts.isJsxAttribute(parent)) return textAttributes.has(parent.name.getText())
  return ts.isJsxElement(parent) || ts.isJsxFragment(parent)
}

export function consoleMessages(source, file) {
  const tree = ts.createSourceFile(file, source, ts.ScriptTarget.Latest, true)
  const messages = new Map()
  const errors = []
  function report(node, message) {
    const { line } = tree.getLineAndCharacterOfPosition(node.getStart(tree))
    errors.push(`${file}:${line + 1} ${message}`)
  }
  function visit(node) {
    if (ts.isCallExpression(node) && ts.isIdentifier(node.expression) && node.expression.text === 'translate') {
      const key = node.arguments[0]
      if (key && ts.isStringLiteral(key)) {
        const arity = node.arguments.length - 1
        if (messages.has(key.text) && messages.get(key.text) !== arity) report(node, 'same translation key must have consistent interpolation counts')
        messages.set(key.text, arity)
      } else {
        report(node, 'translation key must be an explicit string literal')
      }
    }
    if (isInlineJsxCopy(node) || ((ts.isJsxText(node) || ts.isStringLiteralLike(node) || ts.isTemplateLiteralToken(node)) &&
      (han.test(node.text) || cjkPunctuation.test(node.text)) && !isNamedLiteral(node))) {
      report(node, 'UI text must go into a language resource file')
    }
    ts.forEachChild(node, visit)
  }
  visit(tree)
  return { messages, errors }
}
