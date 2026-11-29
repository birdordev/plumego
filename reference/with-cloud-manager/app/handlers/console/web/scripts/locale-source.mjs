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

function isTranslatedValue(node) {
  if (isTranslationCall(node)) return true
  if (ts.isParenthesizedExpression(node)) return isTranslatedValue(node.expression)
  if (ts.isConditionalExpression(node)) return isTranslatedValue(node.whenTrue) || isTranslatedValue(node.whenFalse)
  if (ts.isBinaryExpression(node)) {
    const operator = node.operatorToken.kind
    if (operator === ts.SyntaxKind.AmpersandAmpersandToken) return isTranslatedValue(node.right)
    if (operator === ts.SyntaxKind.BarBarToken || operator === ts.SyntaxKind.QuestionQuestionToken) {
      return isTranslatedValue(node.left) || isTranslatedValue(node.right)
    }
  }
  return false
}

function isComposedTranslation(node) {
  const operands = ts.isTemplateExpression(node) ? node.templateSpans.map(({ expression }) => expression) :
    ts.isBinaryExpression(node) && node.operatorToken.kind === ts.SyntaxKind.PlusToken ? [node.left, node.right] : []
  return operands.some(isTranslatedValue)
}

function containsMarkup(node) {
  return ts.isJsxElement(node) || ts.isJsxFragment(node) || ts.isJsxSelfClosingElement(node) ||
    ts.forEachChild(node, (child) => containsMarkup(child) || undefined)
}

function isComposedJSXMessage(node) {
  if (!ts.isJsxElement(node) && !ts.isJsxFragment(node)) return false
  if (!node.children.every((child) => ts.isJsxText(child) || ts.isJsxExpression(child))) return false
  const values = node.children.flatMap((child) => ts.isJsxExpression(child) && child.expression && !containsMarkup(child.expression)
    ? [child.expression] : [])
  return values.length > 1 && values.some(isTranslatedValue)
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
    if (isComposedTranslation(node) || isComposedJSXMessage(node)) {
      report(node, 'use a translation key with placeholders for composed messages')
    }
    ts.forEachChild(node, visit)
  }
  visit(tree)
  return { messages, errors }
}
