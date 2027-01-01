// HTML that someone's code made, as plain data. The browser only reads it: in a document
// from DOMParser nothing runs and nothing is loaded. The page then builds new elements
// from the fixed list below, without any attribute but the width of table cells.
export interface Part { as?: string; text?: string; parts?: Part[]; across?: number; down?: number }
export interface Cleaned { parts: Part[]; left: string[] }

const shown = new Set(['table', 'caption', 'thead', 'tbody', 'tfoot', 'tr', 'th', 'td', 'h1', 'h2', 'h3', 'h4', 'h5', 'h6', 'ul', 'ol', 'li', 'p', 'br', 'hr', 'pre', 'blockquote', 'dl', 'dt', 'dd', 'b', 'strong', 'i', 'em', 'u', 's', 'sub', 'sup', 'small', 'code'])
/** Headings of a result stand below those of the page. */
const instead: Record<string, string> = { h1: 'h3', h2: 'h4', h3: 'h5', h4: 'h6', h5: 'h6' }
/** These leave with everything in them, and the page says so. */
const named = new Set(['script', 'svg', 'math', 'form', 'input', 'button', 'select', 'textarea', 'iframe', 'frame', 'frameset', 'object', 'embed', 'applet', 'img', 'picture', 'canvas', 'video', 'audio', 'dialog'])
/** These say nothing about the result. */
const silent = new Set(['style', 'head', 'template', 'noscript', 'link', 'meta', 'title', 'base'])
const blocks = new Set(['div', 'section', 'article', 'header', 'footer', 'main', 'figure', 'figcaption'])
const mostParts = 50_000
const deepest = 60
const span = (value: string | null) => {
  const wide = /^\d{1,4}$/.test(value ?? '') ? Number(value) : 1
  return wide > 1 && wide <= 1000 ? wide : undefined
}

export function clean(html: string): Cleaned {
  const left = new Set<string>()
  let count = 0
  function read(from: Node, depth: number): Part[] {
    const parts: Part[] = []
    for (const node of from.childNodes) {
      if (++count > mostParts) {
        left.add('…')
        break
      }
      if (node.nodeType === Node.TEXT_NODE) {
        if (node.nodeValue) parts.push({ text: node.nodeValue })
        continue
      }
      if (node.nodeType !== Node.ELEMENT_NODE) continue
      const name = (node as Element).localName
      if (silent.has(name)) continue
      // A name with a hyphen belongs to a widget.
      if (named.has(name) || name.includes('-')) {
        left.add(name.slice(0, 40))
        continue
      }
      if (depth > deepest) {
        left.add('…')
        continue
      }
      const inside = read(node, depth + 1)
      if (!shown.has(name)) {
        if (name === 'a' && (node as Element).hasAttribute('href')) left.add(name) // its text stays
        // Anything else is only its content. A block still begins on its own line.
        if (blocks.has(name)) parts.push({ as: 'div', parts: inside })
        else parts.push(...inside)
        continue
      }
      const part: Part = { as: instead[name] ?? name, parts: inside }
      if (name === 'td' || name === 'th') {
        const [across, down] = [span((node as Element).getAttribute('colspan')), span((node as Element).getAttribute('rowspan'))]
        if (across) part.across = across
        if (down) part.down = down
      }
      parts.push(part)
    }
    return parts
  }
  const all = new DOMParser().parseFromString(html, 'text/html')
  // What stands first can end up in the head.
  for (const { localName } of all.head.children) if (named.has(localName)) left.add(localName)
  return { parts: read(all.body, 0), left: [...left].sort() }
}
