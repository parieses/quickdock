/**
 * 文件类型图标：文件名 → 一张彩色小图标的 URL。
 *
 * 素材来自 material-icon-theme（MIT，许可证见 public/fileicons/LICENSE），
 * 放在 public/ 下由 asset server 直接吐给 <img>，**不经打包**：八十多张 SVG
 * 内联进主 chunk 只是让首屏多背 200KB base64，而编辑器页同时用到的顶多十来张，
 * 浏览器按 URL 缓存比什么优化都划算。
 *
 * 为什么换掉早先的「lucide 形状 + 语言色」：.go / .py / .c / .ts 共用同一个
 * FileCode 轮廓，只有颜色不同，13px 下根本认不出是哪门语言（用户原话：
 * 「看不出来这个文件是啥」）。这里每门语言有自己的图形，和 VS Code 一致。
 *
 * 查表顺序：完整文件名 → 前缀 → 扩展名。全名优先，否则 vite.config.ts 会被
 * 当成普通 .ts。
 */

export interface FileIconSpec {
  /** 素材名（对应 public/fileicons/<key>.svg），便于调试 */
  key: string
  /** 直接给 <img src> 的地址 */
  url: string
}

const BASE = '/fileicons/'
const FALLBACK = 'document'

/** 完整文件名（小写） */
const BY_NAME: Record<string, string> = {
  dockerfile: 'docker',
  'docker-compose.yml': 'docker',
  'docker-compose.yaml': 'docker',
  '.dockerignore': 'docker',
  makefile: 'makefile',
  gnumakefile: 'makefile',
  'cmakelists.txt': 'cmake',
  'package.json': 'npm',
  'package-lock.json': 'npm',
  'npm-shrinkwrap.json': 'npm',
  '.npmrc': 'npm',
  'pnpm-lock.yaml': 'pnpm',
  'pnpm-workspace.yaml': 'pnpm',
  'yarn.lock': 'yarn',
  '.yarnrc': 'yarn',
  'cargo.toml': 'rust',
  'cargo.lock': 'rust',
  'go.mod': 'go',
  'go.sum': 'go',
  gemfile: 'ruby',
  'gemfile.lock': 'ruby',
  'composer.json': 'php',
  'composer.lock': 'php',
  'readme.md': 'readme',
  'readme.txt': 'readme',
  license: 'license',
  'license.md': 'license',
  'license.txt': 'license',
  copying: 'license',
  unlicense: 'license',
  'changelog.md': 'changelog',
  'changes.md': 'changelog',
  'history.md': 'changelog',
  'todo.md': 'todo',
  'todo.txt': 'todo',
  '.gitignore': 'git',
  '.gitattributes': 'git',
  '.gitmodules': 'git',
  '.gitconfig': 'git',
  '.gitkeep': 'git',
  '.editorconfig': 'editorconfig',
  '.eslintrc': 'eslint',
  '.eslintrc.js': 'eslint',
  '.eslintrc.json': 'eslint',
  '.prettierrc': 'prettier',
  '.babelrc': 'babel',
  '.nvmrc': 'nodejs',
  'nginx.conf': 'nginx',
  'chart.yaml': 'kubernetes',
  'pom.xml': 'maven',
  'build.gradle.kts': 'gradle',
  'requirements.txt': 'python',
  'pyproject.toml': 'python',
  'setup.py': 'python',
  pipfile: 'python',
}

/**
 * 前缀匹配（命中即停，顺序有意义：「tsconfig.」要在「tsconfig」之前没必要，
 * 但「dockerfile.」必须早于「docker」）。
 */
const BY_PREFIX: Array<[string, string]> = [
  ['dockerfile', 'docker'],
  ['docker-compose', 'docker'],
  ['tsconfig', 'tsconfig'],
  ['eslint.config', 'eslint'],
  ['prettier.config', 'prettier'],
  ['babel.config', 'babel'],
  ['tailwind.config', 'tailwindcss'],
  ['vite.config', 'vite'],
  ['vitest.config', 'vitest'],
  ['jest.config', 'jest'],
  ['.mocharc', 'mocha'],
  ['gulpfile', 'gulp'],
  ['gruntfile', 'grunt'],
  ['webpack.config', 'webpack'],
  ['rollup.config', 'rollup'],
  ['kustomization', 'kubernetes'],
  ['.env', 'settings'],
  ['.bashrc', 'console'],
  ['.zshrc', 'console'],
  ['.profile', 'console'],
  ['.bash_profile', 'console'],
  ['changelog', 'changelog'],
  ['license', 'license'],
  ['readme', 'readme'],
]

/** 扩展名（小写，不含点） */
const BY_EXT: Record<string, string> = {
  // 语言
  ts: 'typescript', mts: 'typescript', cts: 'typescript',
  tsx: 'react_ts',
  js: 'javascript', mjs: 'javascript', cjs: 'javascript',
  jsx: 'react',
  vue: 'vue', svelte: 'svelte', astro: 'astro',
  go: 'go',
  php: 'php', phtml: 'php',
  py: 'python', pyi: 'python', pyw: 'python',
  rs: 'rust',
  java: 'java',
  kt: 'kotlin', kts: 'kotlin',
  cs: 'csharp',
  c: 'c', h: 'c',
  cpp: 'cpp', cc: 'cpp', cxx: 'cpp', 'c++': 'cpp', hpp: 'cpp', hh: 'cpp', hxx: 'cpp', ipp: 'cpp', ino: 'cpp',
  m: 'objective-c', mm: 'objective-c',
  rb: 'ruby', rake: 'ruby', gemspec: 'ruby',
  swift: 'swift',
  lua: 'lua',
  dart: 'dart',
  scala: 'scala', sc: 'scala',
  ex: 'elixir', exs: 'elixir',
  erl: 'erlang', hrl: 'erlang',
  hs: 'haskell', lhs: 'haskell',
  clj: 'clojure', cljs: 'clojure', cljc: 'clojure', edn: 'clojure',
  zig: 'zig',
  asm: 'assembly', s: 'assembly',
  r: 'r', rmd: 'r',
  ipynb: 'jupyter',
  // 前端资源
  html: 'html', htm: 'html', xhtml: 'html',
  css: 'css',
  scss: 'sass', sass: 'sass',
  less: 'less',
  styl: 'stylus',
  // 配置/数据
  json: 'json', jsonc: 'json', json5: 'json', webmanifest: 'json',
  yml: 'yaml', yaml: 'yaml',
  toml: 'toml',
  xml: 'xml', xsd: 'xml', xsl: 'xml', xslt: 'xml', plist: 'xml', csproj: 'xml', xaml: 'xml',
  graphql: 'graphql', gql: 'graphql',
  proto: 'proto',
  tf: 'terraform', tfvars: 'terraform', hcl: 'terraform',
  nix: 'nix',
  gradle: 'gradle',
  ini: 'settings', conf: 'settings', cnf: 'settings', cfg: 'settings', properties: 'settings', env: 'settings',
  // 文档
  md: 'markdown', mdx: 'markdown', markdown: 'markdown', rst: 'markdown', adoc: 'markdown',
  txt: 'document', text: 'document', log: 'document', out: 'document',
  // 数据/表格
  sql: 'database', ddl: 'database',
  csv: 'table', tsv: 'table', xls: 'table', xlsx: 'table', xlsm: 'table', ods: 'table',
  // 脚本
  sh: 'console', bash: 'console', zsh: 'console', fish: 'console',
  ps1: 'console', psm1: 'console', bat: 'console', cmd: 'console',
  // 媒体
  png: 'image', jpg: 'image', jpeg: 'image', gif: 'image', webp: 'image',
  ico: 'image', bmp: 'image', avif: 'image', tiff: 'image', tif: 'image',
  svg: 'svg',
  pdf: 'pdf',
  zip: 'zip', rar: 'zip', '7z': 'zip', tar: 'zip', gz: 'zip', bz2: 'zip', xz: 'zip', zst: 'zip', tgz: 'zip',
  woff: 'font', woff2: 'font', ttf: 'font', otf: 'font', eot: 'font',
  // 其它
  diff: 'diff', patch: 'diff',
  lock: 'lock',
  pem: 'key', key: 'key', crt: 'key', cer: 'key', p12: 'key', pfx: 'key', pub: 'key', asc: 'key', gpg: 'key',
  tscn: 'godot', tres: 'godot',
  mlx: 'matlab',
  mk: 'makefile',
  cmake: 'cmake',
}

const cache = new Map<string, FileIconSpec>()

/** 取某个文件名的图标 key（未收录一律走通用文档图标） */
export function fileIconKey(name: string): string {
  const lower = (name || '').toLowerCase()
  if (!lower) return FALLBACK

  const exact = BY_NAME[lower]
  if (exact) return exact

  for (const [prefix, key] of BY_PREFIX) {
    if (lower.startsWith(prefix)) return key
  }

  // 用最后一个点取扩展名：a.b.json 的扩展名是 json；.gitignore 这种
  // 点开头的隐藏文件没有扩展名（dot === 0），交给上面的全名表处理过
  const dot = lower.lastIndexOf('.')
  if (dot <= 0 || dot === lower.length - 1) return FALLBACK
  return BY_EXT[lower.slice(dot + 1)] ?? FALLBACK
}

/**
 * 取某个文件名的图标。内部带缓存：文件树一次渲染几百行，每行都会问一次，
 * 拼字符串本身不贵，但少一次查表就少一次 GC 压力。
 */
export function fileIconFor(name: string): FileIconSpec {
  const hit = cache.get(name)
  if (hit) return hit
  const key = fileIconKey(name)
  const spec: FileIconSpec = { key, url: `${BASE}${key}.svg` }
  cache.set(name, spec)
  return spec
}
