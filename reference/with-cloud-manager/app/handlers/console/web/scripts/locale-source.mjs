import ts from 'typescript'

const han = /\p{Script=Han}/u

function isNamedLiteral(node) {
  const parent = node.parent
  return parent.name === node || parent.moduleSpecifier === node || ts.isLiteralTypeNode(parent) ||
    ts.isComputedPropertyName(parent) || (ts.isElementAccessExpression(parent) && parent.argumentExpression === node)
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
        if (messages.has(key.text) && messages.get(key.text) !== arity) report(node, '同一翻译键的插值数量必须一致')
        messages.set(key.text, arity)
      } else {
        report(node, '翻译键必须是显式字符串')
      }
    }
    if ((ts.isJsxText(node) || ts.isStringLiteralLike(node) || ts.isTemplateLiteralToken(node)) &&
      han.test(node.text) && !isNamedLiteral(node)) {
      report(node, '界面文案须放入语言资源文件')
    }
    ts.forEachChild(node, visit)
  }
  visit(tree)
  return { messages, errors }
}
