#!/usr/bin/env node
// Verifies architectural isolation invariants of the standalone Workbench Host Kernel:
//  1. Go kernel sources NEVER import flagship internal packages or heavy business libraries.
//  2. No flagship business identifiers leak into non-test kernel Go code.
//  3. packages/{sdk,ui,shell}/package.json NEVER depend on heavy business frontend packages.
//  4. Blank Host embedded frontend bundle (`webui/dist/assets`) stays strictly < 250 KiB gzipped.

import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import zlib from 'node:zlib'

const __dirname = path.dirname(fileURLToPath(import.meta.url))
const repoRoot = path.resolve(__dirname, '..')

const FORBIDDEN_GO_SUBSTRINGS = [
  '"dashbord/internal/',
  '"github.com/tp-life/dashbord/internal/',
  'mmcdole/gofeed',
  'go-shiori/go-readability',
  'pkg/sftp',
  'golang.org/x/crypto/ssh',
  'alecthomas/chroma',
  'microcosm-cc/bluemonday',
  'shirou/gopsutil',
]

const FORBIDDEN_NPM_PACKAGES = [
  '@excalidraw/excalidraw',
  '@tiptap/core',
  '@tiptap/react',
  '@xterm/xterm',
  'mermaid',
  'pdfjs-dist',
  'epubjs',
  'shiki',
]

function walkFiles(dir, ext, skipDirs = new Set(['node_modules', 'dist', '.git', 'examples'])) {
  const out = []
  if (!fs.existsSync(dir)) return out
  for (const ent of fs.readdirSync(dir, { withFileTypes: true })) {
    if (skipDirs.has(ent.name)) continue
    const full = path.join(dir, ent.name)
    if (ent.isDirectory()) {
      out.push(...walkFiles(full, ext, skipDirs))
    } else if (!ext || full.endsWith(ext)) {
      out.push(full)
    }
  }
  return out
}

let violations = 0
function fail(msg) {
  console.error(`  [FAIL] ${msg}`)
  violations++
}

console.log('==> 1. Checking Go Host Kernel import & identifier boundaries...')
const goFiles = walkFiles(repoRoot, '.go')
if (goFiles.length === 0) fail('No .go files found')
for (const fp of goFiles) {
  const src = fs.readFileSync(fp, 'utf8')
  const rel = path.relative(repoRoot, fp)
  for (const banned of FORBIDDEN_GO_SUBSTRINGS) {
    if (src.includes(banned)) fail(`${rel} imports forbidden dependency: ${banned}`)
  }
  // Provider SDKs live only in their own sub-modules (e.g. ai/anthropic), never in the core kernel.
  if (src.includes('anthropic-sdk-go') && !rel.startsWith(`ai${path.sep}anthropic${path.sep}`)) {
    fail(`${rel} imports a provider SDK outside its sub-module: anthropic-sdk-go`)
  }
}
const coreGoMod = fs.readFileSync(path.join(repoRoot, 'go.mod'), 'utf8')
if (coreGoMod.includes('anthropic-sdk-go')) fail('go.mod (core kernel) requires anthropic-sdk-go; keep it in ai/anthropic/go.mod')

const FORBIDDEN_GO_IDENTIFIERS = /\b(proxyd|Proxyd|tailscale|Tailscale|SyncMod[A-Z]\w*|TrashNote)\b/
for (const fp of goFiles) {
  if (fp.endsWith('_test.go')) continue
  const code = fs
    .readFileSync(fp, 'utf8')
    .replace(/\/\*[\s\S]*?\*\//g, '')
    .split('\n')
    .map((line) => line.replace(/(^|[^:])\/\/.*$/, '$1'))
  code.forEach((line, i) => {
    const m = line.match(FORBIDDEN_GO_IDENTIFIERS)
    if (m) fail(`${path.relative(repoRoot, fp)}:${i + 1} references flagship business identifier "${m[1]}"`)
  })
}

const goMod = fs.readFileSync(path.join(repoRoot, 'go.mod'), 'utf8')
if (!/^module\s+github\.com\/tp-life\/workbench\s*$/m.test(goMod)) {
  fail('go.mod does not declare module github.com/tp-life/workbench')
}

console.log('==> 2. Checking Frontend Kernel (`packages/{sdk,ui,shell}`) boundaries...')
for (const pkgName of ['sdk', 'ui', 'shell']) {
  const pkgPath = path.join(repoRoot, 'packages', pkgName, 'package.json')
  const pkgJson = JSON.parse(fs.readFileSync(pkgPath, 'utf8'))
  const allDeps = { ...(pkgJson.dependencies || {}), ...(pkgJson.peerDependencies || {}), ...(pkgJson.devDependencies || {}) }
  for (const banned of FORBIDDEN_NPM_PACKAGES) {
    if (banned in allDeps) fail(`packages/${pkgName}/package.json depends on heavy library ${banned}`)
  }
}

console.log('==> 3. Checking Blank Host embedded SPA budget (< 250 KiB gzipped)...')
const distAssets = path.join(repoRoot, 'webui/dist/assets')
if (!fs.existsSync(distAssets)) {
  fail('webui/dist/assets is missing')
} else {
  let gzBytes = 0
  for (const f of fs.readdirSync(distAssets)) {
    gzBytes += zlib.gzipSync(fs.readFileSync(path.join(distAssets, f)), { level: 9 }).length
  }
  const gzKiB = gzBytes / 1024
  console.log(`  Kernel Blank Host SPA gzipped size: ${gzKiB.toFixed(1)} KiB (limit: 250.0 KiB)`)
  if (gzBytes > 250 * 1024) fail(`Kernel SPA gzipped bundle (${gzKiB.toFixed(1)} KiB) exceeds 250 KiB`)
}

if (violations > 0) {
  console.error(`\nBoundary check FAILED with ${violations} violation(s).`)
  process.exit(1)
}
console.log(`\nKernel boundary check PASSED (${goFiles.length} Go kernel files inspected, zero leaks).`)
