#!/usr/bin/env node
/**
 * Builds the pure Workbench Host Kernel SPA (`webui/dist`), the standalone
 * StarterHub showcase SPA (`examples/starter-app/webui/dist`), and optional pilot apps
 * (such as `examples/schedule-workbench/webui/dist`) using the esbuild JS API + Tailwind CSS v4,
 * asserting that the pure kernel frontend stays strictly below the 260 KiB gzipped budget.
 *
 * Compatible out-of-the-box with strict pnpm `.pnpm/` virtual-store layouts (where `esbuild`
 * is a transitive dependency of `vite` rather than hoisted into `node_modules/.bin`), standard
 * npm/yarn hoisted layouts, and standalone exported templates.
 */

import { execFileSync } from 'node:child_process'
import fs from 'node:fs'
import { createRequire } from 'node:module'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import crypto from 'node:crypto'
import zlib from 'node:zlib'

const __dirname = path.dirname(fileURLToPath(import.meta.url))
const repoRoot = path.resolve(__dirname, '..')
// Frontend toolchain root (node_modules with esbuild/tailwindcss/react). Defaults to ./web; set
// WORKBENCH_NODE_ROOT to reuse a distribution's web/ install (e.g. ../dashbord/web).
const nodeRoot = process.env.WORKBENCH_NODE_ROOT || path.join(repoRoot, 'web')

function tryLoadFromRealPkg(pkgJsonPath, moduleId) {
  if (!fs.existsSync(pkgJsonPath)) return null
  try {
    const realPkg = fs.realpathSync(pkgJsonPath)
    const req = createRequire(realPkg)
    return { mod: req(moduleId), pkgDir: path.dirname(realPkg), req }
  } catch {
    return null
  }
}

function scanPnpmStoreForPkg(pnpmDir, pkgPrefix, pkgSubpath, moduleId) {
  if (!fs.existsSync(pnpmDir)) return null
  let entries = []
  try {
    entries = fs.readdirSync(pnpmDir)
  } catch {
    return null
  }
  // Sort descending so newer patch versions win deterministically if multiple exist
  entries.sort().reverse()
  for (const name of entries) {
    if (!name.startsWith(pkgPrefix)) continue
    const candidatePkg = path.join(pnpmDir, name, 'node_modules', pkgSubpath, 'package.json')
    const hit = tryLoadFromRealPkg(candidatePkg, moduleId)
    if (hit) return hit
  }
  return null
}

function resolveEsbuildOnce() {
  // 1. Direct esbuild installation (npm/yarn hoisted, standalone template, or container toolbox)
  const directCandidates = [
    path.join(nodeRoot, 'node_modules/esbuild/package.json'),
    path.join(repoRoot, 'node_modules/esbuild/package.json'),
    '/app/node_modules/esbuild/package.json',
  ]
  for (const pkgPath of directCandidates) {
    const hit = tryLoadFromRealPkg(pkgPath, 'esbuild')
    if (hit) return hit.mod
  }

  // 2. Strict pnpm layout where `vite` is a direct devDependency and `esbuild` is inside `.pnpm/vite@.../node_modules/`
  const viteParents = [
    path.join(nodeRoot, 'node_modules/vite/package.json'),
    path.join(repoRoot, 'node_modules/vite/package.json'),
  ]
  for (const vitePkg of viteParents) {
    const hit = tryLoadFromRealPkg(vitePkg, 'esbuild')
    if (hit) return hit.mod
  }

  // 3. Scan `.pnpm` virtual store directly for `esbuild@*/node_modules/esbuild`
  const pnpmStores = [
    path.join(nodeRoot, 'node_modules/.pnpm'),
    path.join(repoRoot, 'node_modules/.pnpm'),
  ]
  for (const store of pnpmStores) {
    const hit = scanPnpmStoreForPkg(store, 'esbuild@', 'esbuild', 'esbuild')
    if (hit) return hit.mod
  }

  return null
}

function ensureFrontendDepsAndLoadEsbuild() {
  let mod = resolveEsbuildOnce()
  if (mod) return mod

  // Auto-bootstrap `web/node_modules` on a fresh clone if `web/package.json` exists
  const webDir = path.join(repoRoot, 'web')
  if (fs.existsSync(path.join(webDir, 'package.json'))) {
    console.log('[build-workbench-web] Frontend toolchain not found in web/node_modules; installing dependencies...')
    if (fs.existsSync(path.join(webDir, 'pnpm-lock.yaml'))) {
      execFileSync('pnpm', ['install', '--frozen-lockfile'], { cwd: webDir, stdio: 'inherit' })
    } else {
      try {
        execFileSync('pnpm', ['install'], { cwd: webDir, stdio: 'inherit' })
      } catch {
        execFileSync('npm', ['install'], { cwd: webDir, stdio: 'inherit' })
      }
    }
    mod = resolveEsbuildOnce()
    if (mod) return mod
  }

  throw new Error(
    'Unable to resolve the `esbuild` JS API in web/node_modules (direct, via vite, or .pnpm store). ' +
      'Please run `pnpm --dir web install` first.',
  )
}

function loadTailwindModule() {
  // 1. Direct tailwindcss package
  const directDirs = [
    path.join(nodeRoot, 'node_modules/tailwindcss'),
    path.join(repoRoot, 'node_modules/tailwindcss'),
    '/app/node_modules/tailwindcss',
  ]
  for (const dir of directDirs) {
    const hit = tryLoadFromRealPkg(path.join(dir, 'package.json'), 'tailwindcss')
    if (hit) return { mod: hit.mod, dir: hit.pkgDir }
  }

  // 2. Via `@tailwindcss/vite` under strict pnpm
  const twViteParents = [
    path.join(nodeRoot, 'node_modules/@tailwindcss/vite/package.json'),
    path.join(repoRoot, 'node_modules/@tailwindcss/vite/package.json'),
  ]
  for (const parentPkg of twViteParents) {
    const hit = tryLoadFromRealPkg(parentPkg, 'tailwindcss')
    if (hit) {
      const resolvedTwPkg = fs.realpathSync(hit.req.resolve('tailwindcss/package.json'))
      return { mod: hit.mod, dir: path.dirname(resolvedTwPkg) }
    }
  }

  // 3. Scan `.pnpm` store directly
  const pnpmStores = [
    path.join(nodeRoot, 'node_modules/.pnpm'),
    path.join(repoRoot, 'node_modules/.pnpm'),
  ]
  for (const store of pnpmStores) {
    const hit = scanPnpmStoreForPkg(store, 'tailwindcss@', 'tailwindcss', 'tailwindcss')
    if (hit) return { mod: hit.mod, dir: hit.pkgDir }
  }

  return null
}

function walkSourceFiles(dir, out = []) {
  if (!fs.existsSync(dir)) return out
  for (const ent of fs.readdirSync(dir, { withFileTypes: true })) {
    if (ent.name === 'node_modules' || ent.name === 'dist') continue
    const full = path.join(dir, ent.name)
    if (ent.isDirectory()) walkSourceFiles(full, out)
    else if (/\.(ts|tsx|js|jsx|html)$/.test(ent.name)) out.push(full)
  }
  return out
}

function extractTailwindCandidates(files) {
  const set = new Set()
  // Arbitrary values keep their bracketed body whole (calc(), env(), var() with commas and +).
  const tokenRe = /[A-Za-z0-9_:/\-.%!]*\[[^\]\s"'`]+\][A-Za-z0-9_:/\-.%!]*|[A-Za-z0-9_:/\-[\].%!]+/g
  for (const fp of files) {
    const src = fs.readFileSync(fp, 'utf8')
    let m
    while ((m = tokenRe.exec(src)) !== null) {
      const tok = m[0]
      if (tok.length >= 2 && tok.length <= 80) set.add(tok)
    }
  }
  return Array.from(set)
}

const esbuild = ensureFrontendDepsAndLoadEsbuild()
const twInfo = loadTailwindModule()
// 260 KiB strict kernel ceiling (250 until v0.5: the managed connector UI of the extension center,
// workbench-managed-v1, added ~7 KiB in its own lazy chunk).
const GZIP_BUDGET_BYTES = 260 * 1024

const pathsMap = {
  '@workbench/sdk': ['./packages/sdk/src/index.ts'],
  '@workbench/ui': ['./packages/ui/src/index.tsx'],
  '@workbench/shell': ['./packages/shell/src/index.tsx'],
}
if (fs.existsSync(path.join(repoRoot, 'modules/schedule/web/src/index.tsx'))) {
  pathsMap['@workbench-modules/schedule'] = ['./modules/schedule/web/src/index.tsx']
}

const tmpTsconfig = path.join(repoRoot, 'packages/.tsconfig.build.json')
fs.writeFileSync(
  tmpTsconfig,
  JSON.stringify(
    {
      compilerOptions: {
        target: 'ES2022',
        module: 'ESNext',
        moduleResolution: 'bundler',
        jsx: 'react-jsx',
        strict: true,
        baseUrl: repoRoot,
        paths: pathsMap,
      },
    },
    null,
    2,
  ),
)

const targets = [
  {
    name: 'Workbench Blank Host Kernel UI',
    entry: path.join(repoRoot, 'packages/shell/src/standalone.tsx'),
    outDir: path.join(repoRoot, 'webui/dist'),
    scanDirs: [path.join(repoRoot, 'packages/ui/src'), path.join(repoRoot, 'packages/shell/src')],
    title: 'Workbench Host',
    enforceBudget: true,
  },
]

if (fs.existsSync(path.join(repoRoot, 'examples/starter-app/web/src/main.tsx'))) {
  targets.push({
    name: 'StarterHub Showcase App UI',
    entry: path.join(repoRoot, 'examples/starter-app/web/src/main.tsx'),
    outDir: path.join(repoRoot, 'examples/starter-app/webui/dist'),
    scanDirs: [
      path.join(repoRoot, 'packages/ui/src'),
      path.join(repoRoot, 'packages/shell/src'),
      path.join(repoRoot, 'examples/starter-app/web/src'),
    ],
    title: 'StarterHub',
    enforceBudget: false,
  })
} else if (fs.existsSync(path.join(repoRoot, 'web/src/main.tsx')) && !fs.existsSync(path.join(repoRoot, 'web/src/modules/notes'))) {
  // Exported standalone starter template layout
  targets.push({
    name: 'Starter App UI',
    entry: path.join(repoRoot, 'web/src/main.tsx'),
    outDir: path.join(repoRoot, 'webui/dist'),
    scanDirs: [
      path.join(repoRoot, 'packages/ui/src'),
      path.join(repoRoot, 'packages/shell/src'),
      path.join(repoRoot, 'web/src'),
    ],
    title: 'StarterHub',
    enforceBudget: false,
  })
}

if (fs.existsSync(path.join(repoRoot, 'examples/schedule-workbench/web/src/main.tsx'))) {
  targets.push({
    name: 'Schedule Workbench 1:1 Pilot UI',
    entry: path.join(repoRoot, 'examples/schedule-workbench/web/src/main.tsx'),
    outDir: path.join(repoRoot, 'examples/schedule-workbench/webui/dist'),
    scanDirs: [
      path.join(repoRoot, 'packages/ui/src'),
      path.join(repoRoot, 'packages/shell/src'),
      path.join(repoRoot, 'modules/schedule/web/src'),
      path.join(repoRoot, 'examples/schedule-workbench/web/src'),
    ],
    title: 'Workbench · 日程与待办验证台',
    enforceBudget: false,
  })
}

async function compileStylesForTarget(scanDirs, outCssPath) {
  // styles.css is Tailwind + tokens.css; inline the tokens here (relative imports would resolve against Tailwind's dir).
  const rawStyles = fs
    .readFileSync(path.join(repoRoot, 'packages/ui/src/styles.css'), 'utf8')
    .replace('@import "./tokens.css";', () => fs.readFileSync(path.join(repoRoot, 'packages/ui/src/tokens.css'), 'utf8'))
  if (!twInfo) {
    fs.writeFileSync(outCssPath, rawStyles.replace('@import "tailwindcss";', ''), 'utf8')
    return
  }
  const twIndexCss = fs.readFileSync(path.join(twInfo.dir, 'index.css'), 'utf8')
  const mergedInput = rawStyles.replace('@import "tailwindcss";', twIndexCss)
  const compiler = await twInfo.mod.compile(mergedInput, {
    base: twInfo.dir,
    loadStylesheet: async (id, base) => {
      const p = id === 'tailwindcss' ? path.join(twInfo.dir, 'index.css') : path.resolve(base || twInfo.dir, id)
      return { path: p, base: path.dirname(p), content: fs.readFileSync(p, 'utf8') }
    },
  })
  const sourceFiles = scanDirs.flatMap((d) => walkSourceFiles(d))
  const candidates = extractTailwindCandidates(sourceFiles)
  const builtCss = compiler.build(candidates)
  const minified = await esbuild.transform(builtCss, {
    loader: 'css',
    minify: true,
  })
  fs.writeFileSync(outCssPath, minified.code, 'utf8')
}

// Virtual plugin that stubs `@workbench/ui/styles.css` in JS bundles since Tailwind v4 emits `assets/app.css` directly
const virtualStylesShimPlugin = {
  name: 'workbench-styles-shim',
  setup(build) {
    build.onResolve({ filter: /^@workbench\/ui\/styles\.css$/ }, () => ({
      path: 'workbench-styles-shim.css',
      namespace: 'workbench-styles-shim',
    }))
    build.onLoad({ filter: /.*/, namespace: 'workbench-styles-shim' }, () => ({
      contents: '/* compiled via tailwind v4 */',
      loader: 'js',
    }))
  },
}

const nodePathsList = Array.from(
  new Set(
    [
      ...(process.env.NODE_PATH ? process.env.NODE_PATH.split(path.delimiter) : []),
      path.join(nodeRoot, 'node_modules'),
      path.join(repoRoot, 'node_modules'),
      '/app/node_modules',
    ].filter((p) => p && fs.existsSync(p)),
  ),
)

try {
  for (const t of targets) {
    const assetsDir = path.join(t.outDir, 'assets')
    fs.rmSync(t.outDir, { recursive: true, force: true })
    fs.mkdirSync(assetsDir, { recursive: true })

    const result = await esbuild.build({
      absWorkingDir: repoRoot,
      metafile: true,
      entryPoints: { app: t.entry },
      bundle: true,
      splitting: true,
      minify: true,
      format: 'esm',
      target: 'es2022',
      jsx: 'automatic',
      tsconfig: tmpTsconfig,
      nodePaths: nodePathsList,
      plugins: [virtualStylesShimPlugin],
      outdir: assetsDir,
      // Hashed names: /assets/* is served immutable, so an upgrade must never reuse a URL.
      entryNames: '[name]-[hash]',
      chunkNames: 'chunk-[name]-[hash]',
      logLevel: 'warning',
    })

    const entryJS = Object.entries(result.metafile.outputs).find(([, o]) => o.entryPoint)?.[0]
    if (!entryJS) throw new Error(`${t.name}: esbuild produced no entry output`)
    const appJS = path.basename(entryJS)
    const cssTmp = path.join(assetsDir, 'app.css')
    await compileStylesForTarget(t.scanDirs, cssTmp)
    const cssHash = crypto.createHash('sha256').update(fs.readFileSync(cssTmp)).digest('hex').slice(0, 8).toUpperCase()
    const appCSS = `app-${cssHash}.css`
    fs.renameSync(cssTmp, path.join(assetsDir, appCSS))

    const html = `<!doctype html>
<html lang="zh-CN">
  <head>
    <meta charset="UTF-8" />
    <meta name="viewport" content="width=device-width, initial-scale=1.0" />
    <title>${t.title}</title>
    <link rel="stylesheet" href="/assets/${appCSS}" />
  </head>
  <body>
    <div id="root"></div>
    <script type="module" src="/assets/${appJS}"></script>
  </body>
</html>
`
    fs.writeFileSync(path.join(t.outDir, 'index.html'), html, 'utf8')

    let totalRaw = 0
    let totalGz = 0
    for (const file of fs.readdirSync(assetsDir)) {
      const fp = path.join(assetsDir, file)
      const buf = fs.readFileSync(fp)
      totalRaw += buf.length
      totalGz += zlib.gzipSync(buf, { level: 9 }).length
    }
    const kbRaw = (totalRaw / 1024).toFixed(1)
    const kbGz = (totalGz / 1024).toFixed(1)
    console.log(`[build-workbench-web] ${t.name}: raw=${kbRaw} KiB, gzip=${kbGz} KiB -> ${path.relative(repoRoot, t.outDir)}`)

    if (t.enforceBudget && totalGz > GZIP_BUDGET_BYTES) {
      throw new Error(
        `${t.name} exceeded kernel gzip budget: ${kbGz} KiB > ${(GZIP_BUDGET_BYTES / 1024).toFixed(0)} KiB`,
      )
    }
  }
} finally {
  fs.rmSync(tmpTsconfig, { force: true })
  fs.rmSync(path.join(repoRoot, 'packages/.css-shim'), { recursive: true, force: true })
}
