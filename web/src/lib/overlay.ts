const stack: symbol[] = []

export function pushOverlay(): symbol {
  const id = Symbol('overlay')
  stack.push(id)
  return id
}

export function popOverlay(id: symbol) {
  const idx = stack.indexOf(id)
  if (idx >= 0) stack.splice(idx, 1)
}

export function isTopOverlay(id: symbol): boolean {
  return stack.length > 0 && stack[stack.length - 1] === id
}
