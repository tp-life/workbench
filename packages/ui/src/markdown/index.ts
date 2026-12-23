/*
 * @workbench/ui/markdown — stateless Markdown rendering shared by every module that shows Markdown:
 * GFM → sanitized HTML with highlight.js code blocks, the lowlight instance and language list, and the
 * code / prose theme catalogs. A separate entry point so hosts that never render Markdown do not load
 * marked, DOMPurify or highlight.js (they are peer dependencies of this entry only).
 */
export { renderMarkdown } from './render'
export { CODE_LANGUAGES, highlightCode, lowlight } from './highlight'
export { CODE_THEMES, PROSE_THEMES, useCodeTheme } from './themes'
