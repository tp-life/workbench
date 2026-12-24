import { common, createLowlight } from 'lowlight'
import dockerfile from 'highlight.js/lib/languages/dockerfile'
import nginx from 'highlight.js/lib/languages/nginx'
import powershell from 'highlight.js/lib/languages/powershell'
import protobuf from 'highlight.js/lib/languages/protobuf'
import { toHtml } from 'hast-util-to-html'

/** One lowlight instance (highlight.js grammars) for the editor and the preview. */
export const lowlight = createLowlight(common)
lowlight.register({ dockerfile, nginx, powershell, protobuf })
lowlight.registerAlias({
  bash: ['sh', 'zsh', 'console'],
  yaml: ['yml'],
  ini: ['toml', 'conf', 'env'],
  dockerfile: ['docker'],
  javascript: ['js', 'jsx'],
  typescript: ['ts', 'tsx'],
})

/** Languages offered in the code block picker (value '' = auto-detect). */
export const CODE_LANGUAGES: { value: string; label: string }[] = [
  { value: '', label: '自动检测' },
  { value: 'plaintext', label: '纯文本' },
  { value: 'bash', label: 'Bash / Shell' },
  { value: 'yaml', label: 'YAML' },
  { value: 'json', label: 'JSON' },
  { value: 'ini', label: 'INI / TOML / env' },
  { value: 'nginx', label: 'Nginx' },
  { value: 'dockerfile', label: 'Dockerfile' },
  { value: 'sql', label: 'SQL' },
  { value: 'go', label: 'Go' },
  { value: 'python', label: 'Python' },
  { value: 'javascript', label: 'JavaScript' },
  { value: 'typescript', label: 'TypeScript' },
  { value: 'xml', label: 'HTML / XML' },
  { value: 'css', label: 'CSS' },
  { value: 'java', label: 'Java' },
  { value: 'kotlin', label: 'Kotlin' },
  { value: 'rust', label: 'Rust' },
  { value: 'c', label: 'C' },
  { value: 'cpp', label: 'C++' },
  { value: 'csharp', label: 'C#' },
  { value: 'php', label: 'PHP' },
  { value: 'ruby', label: 'Ruby' },
  { value: 'lua', label: 'Lua' },
  { value: 'powershell', label: 'PowerShell' },
  { value: 'protobuf', label: 'Protobuf' },
  { value: 'diff', label: 'Diff' },
  { value: 'makefile', label: 'Makefile' },
  { value: 'markdown', label: 'Markdown' },
  { value: 'mermaid', label: 'Mermaid 图表' },
]

const escapeHtml = (s: string) => s.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;')

/** Highlighted HTML for a code block (escaped plain text when the language is unknown). */
export function highlightCode(code: string, lang?: string): string {
  try {
    if (lang && lowlight.registered(lang)) return toHtml(lowlight.highlight(lang, code))
    if (!lang) return toHtml(lowlight.highlightAuto(code))
  } catch {
    // fall through
  }
  return escapeHtml(code)
}
