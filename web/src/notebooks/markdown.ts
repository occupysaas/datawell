/** Part of a line. Links are shown as text, with their address. */
export type Inline = { text: string; as?: 'strong' | 'em' | 'code' }
export type Block = { as: 'h3' | 'h4' | 'h5' | 'p'; parts: Inline[] } | { as: 'ul' | 'ol'; items: Inline[][] } | { as: 'pre'; text: string }

function inline(text: string): Inline[] {
  const parts: Inline[] = []
  let end = 0
  for (const found of text.matchAll(/`([^`]+)`|\*\*([^*]+)\*\*|\*([^*\s][^*]*)\*/g)) {
    if (found.index > end) parts.push({ text: text.slice(end, found.index) })
    if (found[1]) parts.push({ text: found[1], as: 'code' })
    else if (found[2]) parts.push({ text: found[2], as: 'strong' })
    else parts.push({ text: found[3]!, as: 'em' })
    end = found.index + found[0].length
  }
  if (end < text.length) parts.push({ text: text.slice(end) })
  return parts
}

/**
 * Reads the common parts of Markdown: headings, lists, code, bold and italics.
 * The page shows the result as text in its own elements. No HTML from a notebook
 * ever reaches it (docs/user-code.md, rule 2).
 */
export function readMarkdown(text: string): Block[] {
  const blocks: Block[] = []
  let open: string[] = []
  const finish = () => {
    if (open.length) blocks.push({ as: 'p', parts: inline(open.join(' ')) })
    open = []
  }
  const lines = text.replace(/^\s*%md(?:-sandbox)?\b/, '').split(/\r?\n/)
  for (let i = 0; i < lines.length; i++) {
    const line = lines[i]!.trim()
    if (line.startsWith('```')) {
      finish()
      const code = []
      while (++i < lines.length && !lines[i]!.trim().startsWith('```')) code.push(lines[i])
      blocks.push({ as: 'pre', text: code.join('\n') })
      continue
    }
    const heading = /^(#{1,6})\s+(.*)$/.exec(line)
    const item = /^(?:[-*+]|(\d+)[.)])\s+(.*)$/.exec(line)
    if (heading) {
      finish()
      blocks.push({ as: (['h3', 'h4'] as const)[heading[1]!.length - 1] ?? 'h5', parts: inline(heading[2]!) })
    } else if (item) {
      finish()
      const as = item[1] ? 'ol' : 'ul'
      const last = blocks.at(-1)
      if (last?.as === as && lines[i - 1]?.trim()) last.items.push(inline(item[2]!))
      else blocks.push({ as, items: [inline(item[2]!)] })
    } else if (line) open.push(line)
    else finish()
  }
  finish()
  return blocks
}
