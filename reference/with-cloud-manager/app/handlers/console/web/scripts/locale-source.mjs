import ts from 'typescript'

const han = /\p{Script=Han}/u
const letter = /\p{L}/u
const cjkPunctuation = /[、。〈〉《》「」『』【】！（），：；？]/u
const translationFunctions = new Set(['translate', 'translateRich'])
const textAttributes = new Set([
  'alt', 'aria-description', 'aria-label', 'aria-roledescription', 'aria-valuetext', 'caption',
  'description', 'emptyText', 'heading', 'help', 'hint', 'label', 'message', 'placeholder', 'title',
])

function isNamedLiteral(node) {
  const parent = node.parent
  return parent.name === node || parent.moduleSpecifier === node || ts.isLiteralTypeNode(parent) ||
    ts.isComputedPropertyName(parent) || (ts.isElementAccessExpression(parent) && parent.argumentExpression === node)
}

function isTranslationCall(node) {
  return ts.isCallExpression(node) && ts.isIdentifier(node.expression) && translationFunctions.has(node.expression.text)
}

function jsxTextField(node) {
  const parent = node.parent
  if (ts.isJsxAttribute(parent)) {
    const name = parent.name.getText()
    return textAttributes.has(name) ? name : undefined
  }
  if (ts.isJsxElement(parent) || ts.isJsxFragment(parent)) return 'children'

  if (ts.isParenthesizedExpression(parent) || ts.isJsxExpression(parent) || ts.isTemplateExpression(parent) ||
    ts.isTemplateSpan(parent) || (ts.isConditionalExpression(parent) && node !== parent.condition)) {
    return jsxTextField(parent)
  }
  if (ts.isBinaryExpression(parent)) {
    const operator = parent.operatorToken.kind
    if (operator === ts.SyntaxKind.PlusToken || operator === ts.SyntaxKind.BarBarToken ||
      operator === ts.SyntaxKind.QuestionQuestionToken || (operator === ts.SyntaxKind.AmpersandAmpersandToken && node === parent.right)) {
      return jsxTextField(parent)
    }
  }
}

function isInlineJsxCopy(node) {
  if (ts.isJsxText(node)) return letter.test(node.text)
  return (ts.isStringLiteralLike(node) || ts.isTemplateLiteralToken(node)) &&
    letter.test(node.text) && jsxTextField(node) !== undefined
}

function isComposedTextAttribute(node) {
  const operands = ts.isTemplateExpression(node) ? node.templateSpans.map(({ expression }) => expression) :
    ts.isBinaryExpression(node) && node.operatorToken.kind === ts.SyntaxKind.PlusToken ? [node.left, node.right] : []
  const hasTranslation = operands.some((operand) => {
    while (ts.isParenthesizedExpression(operand)) operand = operand.expression
    return isTranslationCall(operand)
  })
  if (!hasTranslation) return false
  const field = jsxTextField(node)
  return field !== undefined && field !== 'children'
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
    if (isTranslationCall(node)) {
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
    if (isComposedTextAttribute(node)) report(node, 'use a translation key with placeholders for composed text attributes')
    ts.forEachChild(node, visit)
  }
  visit(tree)
  return { messages, errors }
}
