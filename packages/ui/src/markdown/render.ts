import { marked, type Tokens } from 'marked'
import DOMPurify from 'dompurify'
import { highlightCode } from './highlight'

marked.setOptions({ gfm: true, breaks: false })
marked.use({
  renderer: {
    // Same highlighting (highlight.js grammars + hljs classes) as the block editor.
    code({ text, lang }: Tokens.Code) {
      const l = (lang || '').trim().split(/\s+/)[0].toLowerCase()
      return `<pre><code class="hljs${l ? ' language-' + l.replace(/[^\w+-]/g, '') : ''}">${highlightCode(text, l || undefined)}</code></pre>\n`
    },
  },
})

/** Markdown → sanitized HTML (GFM, highlight.js code blocks) (scripts, handlers and javascript: URLs removed). */
export function renderMarkdown(md: string): string {
  const html = marked.parse(md, { async: false }) as string
  const clean = DOMPurify.sanitize(html, { USE_PROFILES: { html: true } })
  // Hydrate custom hex colours on <span data-color="#..."> and <mark data-color="#...">.
  return clean.replace(/<(span|mark)(\s+[^>]*?)data-color="(#[0-9a-fA-F]{6}(?:[0-9a-fA-F]{2})?)"([^>]*)>/g, (_m, tag, before, hex, after) => {
    const prop = tag === 'span' ? 'color' : 'background-color'
    const c = (hex as string).toLowerCase()
    return `<${tag}${before}data-color="${c}" style="${prop}:${c}"${after}>`
  })
}
