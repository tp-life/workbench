#!/usr/bin/env node
import { execFileSync } from 'node:child_process'
import fs from 'node:fs'
import { createRequire } from 'node:module'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const __dirname = path.dirname(fileURLToPath(import.meta.url))
const repoRoot = path.resolve(__dirname, '..')
const extraNodeRoot = process.env.WORKBENCH_NODE_ROOT || ''

function tryLoad(pkgJsonPath, modId) {
  if (!pkgJsonPath || !fs.existsSync(pkgJsonPath)) return null
  try {
    return createRequire(fs.realpathSync(pkgJsonPath))(modId)
  } catch {
    return null
  }
}

function findRoots() {
  return [repoRoot, extraNodeRoot].filter(Boolean)
}

function loadEsbuild() {
  for (const root of findRoots()) {
    for (const rel of ['node_modules/esbuild/package.json', 'node_modules/vite/package.json']) {
      const mod = tryLoad(path.join(root, rel), 'esbuild')
      if (mod) return mod
    }
    const pnpmDir = path.join(root, 'node_modules/.pnpm')
    if (fs.existsSync(pnpmDir)) {
      for (const ent of fs.readdirSync(pnpmDir).sort().reverse()) {
        if (!ent.startsWith('esbuild@')) continue
        const mod = tryLoad(path.join(pnpmDir, ent, 'node_modules/esbuild/package.json'), 'esbuild')
        if (mod) return mod
      }
    }
  }
  throw new Error('esbuild not found (set WORKBENCH_NODE_ROOT or install devDependencies)')
}

function findNodeModulesDir() {
  for (const root of findRoots()) {
    const nm = path.join(root, 'node_modules')
    if (fs.existsSync(path.join(nm, '.bin/tsc'))) return nm
  }
  throw new Error('tsc not found in node_modules')
}

const esbuild = loadEsbuild()
const nmDir = findNodeModulesDir()
const tscBin = path.join(nmDir, '.bin/tsc')

const externalDeps = [
  'react',
  'react-dom',
  'react/jsx-runtime',
  'lucide-react',
  '@workbench/sdk',
  '@workbench/ui',
  '@workbench/ui/styles.css',
  '@workbench/shell',
  // Peer dependencies of @workbench/ui/markdown (optional for hosts that never import that entry).
  'marked',
  'dompurify',
  'lowlight',
  'hast-util-to-html',
  'highlight.js/*',
]

const packages = [
  { name: '@workbench/sdk', dir: path.join(repoRoot, 'packages/sdk'), entries: { index: 'src/index.ts' } },
  {
    name: '@workbench/ui',
    dir: path.join(repoRoot, 'packages/ui'),
    entries: { index: 'src/index.tsx', markdown: 'src/markdown/index.ts', datetime: 'src/datetime/index.ts' },
    copyFiles: [['src/styles.css', 'dist/styles.css'], ['src/tokens.css', 'dist/tokens.css']],
  },
  {
    name: '@workbench/shell',
    dir: path.join(repoRoot, 'packages/shell'),
    entries: { index: 'src/index.tsx', standalone: 'src/standalone.tsx', settings: 'src/settings.ts', reading: 'src/reading.ts' },
  },
]

const tmpTsconfig = path.join(repoRoot, 'packages/.tsconfig.pkgbuild.json')

try {
  for (const pkg of packages) {
    const distDir = path.join(pkg.dir, 'dist')
    fs.rmSync(distDir, { recursive: true, force: true })
    fs.mkdirSync(distDir, { recursive: true })

    const entryPoints = Object.fromEntries(
      Object.entries(pkg.entries).map(([k, v]) => [k, path.join(pkg.dir, v)]),
    )

    await esbuild.build({
      absWorkingDir: pkg.dir,
      entryPoints,
      bundle: true,
      format: 'esm',
      target: 'es2022',
      jsx: 'automatic',
      sourcemap: true,
      external: externalDeps,
      outdir: distDir,
      entryNames: '[name]',
      // Keep dynamic import() boundaries as real chunks (lazy settings / connector panes stay out of
      // a consumer's main bundle) and share code between entries instead of bundling it twice.
      splitting: true,
      chunkNames: 'chunks/[name]-[hash]',
      logLevel: 'warning',
    })

    for (const [srcRel, dstRel] of pkg.copyFiles || []) {
      fs.copyFileSync(path.join(pkg.dir, srcRel), path.join(pkg.dir, dstRel))
    }

    const tsconfig = {
      compilerOptions: {
        target: 'ES2022',
        module: 'ESNext',
        moduleResolution: 'bundler',
        jsx: 'react-jsx',
        strict: true,
        skipLibCheck: true,
        declaration: true,
        emitDeclarationOnly: true,
        rootDir: path.join(pkg.dir, 'src'),
        outDir: distDir,
        typeRoots: [path.join(nmDir, '@types')],
        paths: {
          '@workbench/sdk': [path.join(repoRoot, 'packages/sdk/dist/index.d.ts')],
          '@workbench/ui': [path.join(repoRoot, 'packages/ui/dist/index.d.ts')],
          '@workbench/shell': [path.join(repoRoot, 'packages/shell/dist/index.d.ts')],
          react: [path.join(nmDir, '@types/react')],
          'react-dom': [path.join(nmDir, '@types/react-dom')],
          'lucide-react': [path.join(nmDir, 'lucide-react')],
          marked: [path.join(nmDir, 'marked')],
          dompurify: [path.join(nmDir, 'dompurify')],
          lowlight: [path.join(nmDir, 'lowlight')],
          'hast-util-to-html': [path.join(nmDir, 'hast-util-to-html')],
          'highlight.js/*': [path.join(nmDir, 'highlight.js/*')],
        },
      },
      include: [path.join(pkg.dir, 'src/**/*')],
    }
    fs.writeFileSync(tmpTsconfig, JSON.stringify(tsconfig, null, 2))
    execFileSync(tscBin, ['-p', tmpTsconfig], { cwd: repoRoot, stdio: 'inherit' })
    console.log(`[build-workbench-packages] ${pkg.name}: built ${fs.readdirSync(distDir).length} files`)
  }
} finally {
  fs.rmSync(tmpTsconfig, { force: true })
}
