/**
 * Service worker：扩展与 QuickDock 本地 API 之间的唯一通道。
 *
 * 为什么所有网络请求都放在这里，而不是 content script：
 *   - content script 跑在页面上下文里，跨域请求会受页面的同源策略约束，
 *     还会把 token 暴露给页面脚本；
 *   - MV3 的 service worker 属于扩展自身来源（chrome-extension://），
 *     fetch 127.0.0.1 既不受页面 CORS 限制，也不需要页面参与。
 * 结果就是：页面永远接触不到 token，只拿到「这一次」要填的值。
 *
 * 通信协议（chrome.runtime 消息）：
 *   PAGE_READY      content → bg   页面有登录表单，问要不要显示建议条
 *   MATCH           content → bg   按 host 取候选
 *   REVEAL          content → bg   取单条明文
 *   CACHE_TYPED     content → bg   用户刚敲进密码框，先存一份待提交候选
 *   MAYBE_SAVE      content → bg   刚提交了一个密码，判断要不要提示保存
 *   GET_PENDING     content → bg   新页面加载，问「上一页有没有没确认的提交」
 *   SAVE            content → bg   用户点了「保存」
 *   DISMISS         content → bg   用户点了「不用了」，别再弹
 *   TOUCH           content → bg   密码一致，只记一次使用
 *   SET_CREDENTIAL  popup   → bg   填充指定条目（转给当前 tab 的 content）
 *   CLIP_NOTE       popup   → bg   剪藏当前页（标题/URL/选中文本）到笔记
 */

/** 默认端口；QuickDock 侧被占用时会顺延，options 页可探测。 */
const DEFAULT_PORT = 9240
const DEFAULT_TIMEOUT_MS = 8000

/**
 * 待确认提交的缓存键。
 *
 * 为什么必须存在 background 而不是页面里：登录成功后整页会跳走，
 * content script 连同它的内存一起销毁 —— 用户根本来不及点「保存」。
 * 存在这里（storage.session，仅内存、浏览器关闭即失效），新页面加载时
 * 再把它捞回来补一次提示。这是「登录完没存进库」最主要的那条漏路。
 */
/** 候选有效期：超过它就不再打扰（用户可能只是中途去看了别的页面）。 */
const PENDING_TTL_MS = 3 * 60 * 1000

// ---- 配置读写 ----

async function getConfig() {
  const { qdPort = DEFAULT_PORT, qdToken = '' } = await chrome.storage.local.get(['qdPort', 'qdToken'])
  return { port: qdPort, token: qdToken, baseUrl: `http://127.0.0.1:${qdPort}` }
}

async function setConfig(patch) {
  await chrome.storage.local.set(patch)
}

/** 本地 API 请求。失败一律抛出可读错误，调用方决定怎么显示。 */
async function api(path, { method = 'GET', body } = {}) {
  const { baseUrl, token } = await getConfig()
  const controller = new AbortController()
  // QuickDock 没启动时 fetch 会挂到系统超时（可能几十秒），
  // 而用户此刻正等着登录 —— 8 秒足够本地回环往返了。
  const timer = setTimeout(() => controller.abort(), DEFAULT_TIMEOUT_MS)
  try {
    const res = await fetch(baseUrl + path, {
      method,
      headers: {
        'Content-Type': 'application/json',
        ...(token ? { Authorization: `Bearer ${token}` } : {}),
      },
      body: body ? JSON.stringify(body) : undefined,
      signal: controller.signal,
    })
    const data = await res.json().catch(() => ({}))
    if (!res.ok) {
      throw new Error(data.msg || `QuickDock 返回 ${res.status}`)
    }
    if (data.code && data.code !== 0) {
      throw new Error(data.msg || 'QuickDock 返回错误')
    }
    return data
  } catch (e) {
    if (e.name === 'AbortError') {
      throw new Error('连接 QuickDock 超时，请确认应用正在运行')
    }
    throw e
  } finally {
    clearTimeout(timer)
  }
}

/** 探测可用端口：QuickDock 被占用时会从 9240 顺延，最多试 10 个。 */
async function probePort() {
  for (let p = DEFAULT_PORT; p < DEFAULT_PORT + 10; p++) {
    try {
      const res = await fetch(`http://127.0.0.1:${p}/vault/status`, { method: 'GET' })
      if (res.ok) {
        const data = await res.json()
        if (data && data.app === 'quickdock') return p
      }
    } catch {
      // 这个端口没人监听，继续下一个
    }
  }
  return 0
}

// ---- 待确认提交 ----

/**
 * 取站点主域（近似 eTLD+1）。
 *
 * 登录页和登录后的首页经常不同子域（login.foo.com → app.foo.com），
 * 只比 host 会让跳转后的提示被判定成「不是一个站」而丢掉。
 * 真 eTLD+1 需要公共后缀表（几十 KB），这里用最小规则覆盖常见多段后缀。
 */
function siteOf(host) {
  const raw = String(host || '').toLowerCase().replace(/^www\./, '')
  if (!raw) return ''
  // IP 没有「主域」概念，只能整体当一个站点。
  // 不特判的话 192.168.1.10 会被切成 "1.10"，整个网段挤进同一个桶。
  if (/^\d{1,3}(\.\d{1,3}){3}$/.test(raw) || raw.includes(':')) return raw

  const parts = raw.split('.').filter(Boolean)
  if (parts.length <= 2) return parts.join('.')
  const second = parts[parts.length - 2]
  const multi = ['co', 'com', 'net', 'org', 'gov', 'edu', 'ac']
  const take = multi.includes(second) && parts[parts.length - 1].length === 2 ? 3 : 2
  return parts.slice(-take).join('.')
}

/**
 * 「刚提交、还没确认」的密码，按站点分桶。
 *
 * 早期是一个全局单键 qdPendingSave —— 同时登录两个网站时后写的覆盖前一个，
 * 表现为「第二个站保存后，第一个站的记录被顶掉」，甚至把 B 站的密码
 * 当成 A 站的新密码去比对。分桶后两个站互不干扰。
 */
const PENDING_PREFIX = 'qdPendingSave:'

function pendingKeyFor(host) {
  // 用 site 而不是完整 host：同站跳转（login.x.com → app.x.com）共用一个桶。
  return PENDING_PREFIX + siteOf(host || '')
}

async function readPending(host) {
  const key = pendingKeyFor(host)
  const stored = await chrome.storage.session.get(key)
  const p = stored?.[key]
  if (!p || !p.secret) return null
  if (Date.now() - (p.at || 0) > PENDING_TTL_MS) {
    await chrome.storage.session.remove(key)
    return null
  }
  return p
}

async function writePending(p) {
  if (!p?.host) return
  await chrome.storage.session.set({ [pendingKeyFor(p.host)]: p })
}

async function clearPending(host) {
  if (host) {
    await chrome.storage.session.remove(pendingKeyFor(host))
    return
  }
  // 没有 host 就清空所有桶（DISMISS 兜底的场景）。
  const all = await chrome.storage.session.get(null)
  const keys = Object.keys(all).filter((k) => k.startsWith(PENDING_PREFIX))
  if (keys.length) await chrome.storage.session.remove(keys)
}

/**
 * 最近 withinMs 内提交过、且还没确认的一条（跨站）。
 *
 * OAuth 登录会「A 站提交 → 回跳 B 站」，那条记录落在 A 站的桶里，
 * 只看当前站就漏了。这里只认时间窗口，窗口外一律不打扰。
 */
async function readRecentPending(withinMs) {
  const all = await chrome.storage.session.get(null)
  let best = null
  for (const [k, v] of Object.entries(all)) {
    if (!k.startsWith(PENDING_PREFIX) || !v?.secret) continue
    if (Date.now() - (v.at || 0) > PENDING_TTL_MS) {
      await chrome.storage.session.remove(k)
      continue
    }
    if (!best || (v.at || 0) > (best.at || 0)) best = v
  }
  if (!best) return null
  if (Date.now() - (best.at || 0) > withinMs) return null
  return best
}

// ---- 注入可行性判断 ----

/**
 * Chrome 不允许扩展注入的页面协议。
 *
 * 报错原文是 `Cannot access a chrome-extension:// URL of different extension`，
 * 触发场景其实很常见：打开一个 PDF（它跑在 Chrome 自带的 pdf 扩展里）、
 * 停在别的扩展的选项页、或者停在应用商店页。原样丢给用户看只会让人
 * 以为是密码库坏了。
 */
const NO_INJECT_SCHEME = /^(chrome|edge|brave|opera|vivaldi|about|devtools|view-source|chrome-extension|extension|moz-extension|safari-extension):/i

function isNoInjectUrl(url) {
  if (!url) return false // 拿不到地址时先放行，交给后面的错误兜底
  return NO_INJECT_SCHEME.test(url) || /^https:\/\/(chromewebstore\.google\.com|chrome\.google\.com\/webstore)/i.test(url)
}

function noInjectReason(url) {
  if (/^chrome-extension:/i.test(url)) {
    return '当前标签页是另一个扩展的页面（比如 PDF 阅读器），扩展不能往这里注入。换一个普通网页再用。'
  }
  if (/chromewebstore|chrome\.google\.com\/webstore/i.test(url)) {
    return 'Chrome 应用商店的页面不允许扩展注入。'
  }
  return '当前是浏览器内部页面（设置、扩展管理、新标签页等），扩展不能注入。换一个普通网页再用。'
}

/** 把 executeScript 的原生报错翻成一句人话。 */
function describeInjectError(e) {
  const msg = String(e?.message || e || '')
  if (/different extension/i.test(msg)) return '这个页面里嵌了其他扩展的内容，Chrome 不允许在这里执行脚本。'
  if (/extensions gallery/i.test(msg)) return 'Chrome 应用商店的页面不允许扩展注入。'
  if (/cannot be scripted|Cannot access contents/i.test(msg)) return '这个页面不允许扩展执行脚本（多半是浏览器内部页或商店页）。'
  return msg || '无法检查当前页面'
}

// ---- 业务 ----

/** 按 host 找候选。content 只知道域名，不知道用户存的是 example.com 还是 www.example.com，
 *  归一化交给后端（match.go 的 normalizeHost），这里原样传。 */
async function matchByHost(host) {
  const q = new URLSearchParams({ kind: 'login', host: host || '' })
  const data = await api(`/vault/match?${q.toString()}`)
  return data.items || []
}

/**
 * 当前标签页的 host。
 *
 * 拿不到就返回空串：`chrome://`、`about:blank`、扩展自己的页面都没有
 * 「关联站点」这个概念，调用方据此退回全库。
 */
async function activeTabHost() {
  try {
    const [tab] = await chrome.tabs.query({ active: true, currentWindow: true })
    return new URL(tab?.url || '').hostname || ''
  } catch {
    return ''
  }
}

async function reveal(id) {
  const data = await api('/vault/reveal', { method: 'POST', body: { id } })
  return { username: data.username || '', secret: data.secret || '' }
}

/**
 * 用户名比较一律走这里。
 *
 * 全角空格、前后空白、大小写都不该让同一个账号被当成两个：判错的代价不是
 * 多一条记录，而是把已存好的密码当成「另一个账号」再存一条，从此两条都
 * 可能是旧密码。
 */
function normUser(s) {
  return String(s || '').replace(/\u3000/g, ' ').trim().toLowerCase()
}

/**
 * 判断刚提交的密码该不该提示保存。
 *
 * 结果：
 *   'same'    库里已有完全相同的一条 → 只 touch，不打扰
 *   'update'  **同一个账号**、密码不同 → 提示「更新这条」
 *   'new'     没有这个账号 → 提示「保存」（同站还有别的账号也一样新建）
 *
 * 「同一个账号」的判据只有用户名：同域名不同用户名是两个账号，各存各的。
 * 以前用户名对不上时会退化成「拿本站第一条当更新目标」，于是给第二个账号
 * 登录一次就把第一个账号的密码覆盖掉——这种破坏事后很难发现。
 *
 * 为什么必须在这里比对（而不是让 content 自己决定）：比对要解密，
 * 而解密只能发生在拿到 token 的这一层。
 */
async function classifySubmission(payload) {
  const { host, username, secret } = payload
  if (!secret) return { action: 'none' }
  // 没有域名就无法判断这是哪个站的密码：既不能提示，更不能拿去覆盖某条。
  // （iframe / about:blank 里 location.hostname 可能是空串）
  if (!host) return { action: 'none' }

  const items = await matchByHost(host)
  const want = normUser(username)
  const sameUser = want ? items.filter((it) => normUser(it.username) === want) : []

  /** 密码一字不差的就算已经存过（并记一次使用），返回 true。 */
  const keepIfSameSecret = async (pool) => {
    for (const it of pool) {
      if (!it.hasSecret) continue
      try {
        const full = await reveal(it.id)
        if (full.secret === secret) {
          await api('/vault/touch', { method: 'POST', body: { id: it.id } })
          return true
        }
      } catch {
        // 单条解密失败（密钥换了 / 数据坏了）不该打断整个判断，
        // 继续比下一条；全都失败时自然往下走。
      }
    }
    return false
  }

  if (want) {
    // 只和同名条目比：不同账号即使密码相同，也该各存一条。
    if (await keepIfSameSecret(sameUser)) return { action: 'same' }
    if (!sameUser.length) {
      // 本站已有别的账号 → 这是第二个账号，新建。已有记录时强制让用户看一眼：
      // 用户名打错一个字就会多出一条永远用不上的记录。
      return items.length
        ? { action: 'new', existing: items.length, needsConfirm: true }
        : { action: 'new', existing: 0 }
    }
    return { action: 'update', id: sameUser[0].id, name: sameUser[0].name, username: sameUser[0].username || '' }
  }

  // 没抓到用户名：分步登录的第二屏（只输密码）、用户名框被拆进别的 iframe 等。
  // 只能靠密码内容认人：和全站比一遍，相同就当已经存过。
  if (await keepIfSameSecret(items)) return { action: 'same' }
  if (!items.length) return { action: 'new', existing: 0 }
  if (items.length === 1) {
    // 全站只有一条，只可能是它，照旧更新。
    return { action: 'update', id: items[0].id, name: items[0].name, username: items[0].username || '' }
  }
  // 有多条却不知道是哪一条：新建比覆盖别人的密码安全，但必须问过 ——
  // 否则每次登录都会悄悄多一条重复记录。
  return { action: 'new', existing: items.length, needsConfirm: true, ambiguous: true }
}

async function saveEntry(payload) {
  const { host, url, username, secret, name } = payload
  // 没有 host 的条目存进去也没法再匹配出来，而且会污染按站点分桶的判定。
  if (!host) throw new Error('识别不到当前网站的域名，未保存')
  const data = await api('/vault/save', {
    method: 'POST',
    body: {
      id: '',
      name: name || host || username || '网页登录',
      kind: 'login',
      username: username || '',
      secret: secret || '',
      clearSecret: false,
      host: host || '',
      port: 0,
      url: url || '',
      notes: '',
      tags: '',
      source: 'browser',
      sourceId: host || '',
      favorite: false,
    },
  })
  return data
}

async function updateEntry(id, payload) {
  // payload.host 为空会把既有条目的域名清成空串 —— 那条从此再也匹配不到。
  if (!payload.host) throw new Error('识别不到当前网站的域名，未更新')
  // 用户名留空会把库里存着的用户名一起清掉（/vault/save 的更新是整行覆盖，
  // 留空不等于「不修改」）。分步登录的第二屏抓不到用户名，走的就是这条路，
  // 清掉之后按用户名匹配再也对不上，下次登录就会多出一条重复记录。
  let username = payload.username || ''
  if (!username) {
    try {
      username = (await reveal(id)).username || ''
    } catch {
      // 取不到就按空处理：宁可少存一个用户名，也不要让「更新」失败。
    }
  }
  await api('/vault/save', {
    method: 'POST',
    body: {
      id,
      // 名称只在真的拿着旧条目名时才带（verdict.name）。用 host 兜底等于
      // 把用户在应用里改过的名字改成域名 —— 后端对空名称会保留原值。
      name: payload.name || '',
      kind: 'login',
      username,
      secret: payload.secret || '',
      clearSecret: false,
      host: payload.host || '',
      port: 0,
      url: payload.url || '',
      notes: '',
      tags: '',
      source: 'browser',
      sourceId: payload.host || '',
      favorite: false,
    },
  })
}

// ---- 自动保存 ----

/**
 * 自动保存开关，默认开。
 *
 * 只对「新密码」生效：覆盖已有条目仍然要用户点头 ——
 * 登录失败时输错的那一次不覆盖掉正确密码，是这里唯一的硬约束。
 */
async function autoSaveEnabled() {
  const { qdAutoSave = true } = await chrome.storage.local.get('qdAutoSave')
  return !!qdAutoSave
}

/**
 * 按用户设置决定「要不要问」。
 *
 * 自动保存失败（应用没开、密钥失效）时退回手动确认 ——
 * 至少让用户看到那张卡，而不是静默以为存过了。
 */
async function applyVerdict(verdict, payload) {
  if (!verdict || verdict.action === 'none' || verdict.action === 'same') return verdict
  if (verdict.action !== 'new') return verdict
  // needsConfirm：同站已有账号、或是没识别出用户的第二种情况。这类「新建」
  // 无人看着就落库，用户名的错字、抓不到用户名时的重复记录都会静默积累。
  if (verdict.needsConfirm) return verdict
  if (!(await autoSaveEnabled())) return verdict
  try {
    await saveEntry(payload)
    return { action: 'saved' }
  } catch {
    return verdict
  }
}

// ---- 消息分发 ----

chrome.runtime.onMessage.addListener((msg, sender, sendResponse) => {
  // 返回 true 表示异步 sendResponse，缺了它 Chrome 会立刻关掉通道、前端拿到 undefined。
  handleMessage(msg, sender).then(sendResponse).catch((e) => {
    sendResponse({ ok: false, error: e.message || String(e) })
  })
  return true
})

async function handleMessage(msg, sender) {
  switch (msg?.type) {
    case 'MATCH': {
      const items = await matchByHost(msg.host)
      return { ok: true, items }
    }
    case 'REVEAL': {
      const full = await reveal(msg.id)
      return { ok: true, ...full }
    }
    case 'MAYBE_SAVE': {
      const payload = msg.payload || {}
      const verdict = await applyVerdict(await classifySubmission(payload), payload)
      // 只有「不需要再问」才清缓存。需要保存时**故意不标记已提示**：
      // 这张卡 20 秒后自己消失，而用户可能同时已经跳走 —— 留着让新页面
      // 再问一次，比让密码悄悄丢掉强。
      if (!verdict || ['none', 'same', 'saved'].includes(verdict.action)) {
        await clearPending(payload.host)
      } else {
        // 用提交时的值刷新缓存（用户最后一秒改的那一位，防抖可能还没写进去）。
        await writePending({ ...payload, at: Date.now(), prompted: false })
      }
      return { ok: true, verdict }
    }
    // 用户每敲一下密码就缓存一份：提交瞬间页面可能就卸载了，
    // 那时的 sendMessage 不可靠，必须提前留底。
    case 'CACHE_TYPED': {
      const p = msg.payload || {}
      if (!p.secret || !p.host) return { ok: true }
      await writePending({ ...p, at: Date.now(), prompted: false })
      return { ok: true }
    }
    // 新页面加载：上一页有没有「提交了但没来得及确认」的密码。
    case 'GET_PENDING': {
      // 先看当前站自己的桶（登录页 → 首页这类同站跳转）。
      let p = await readPending(msg.host)
      // 跨站捞（OAuth：A 站提交 → 回跳 B 站）默认只给「页面上真有密码框」
      // 的页面开。否则用户登录完 A 站，接下来 30 秒里打开的每个网站都会
      // 去捞那条记录，命中了就弹卡 —— 明明没在登录的页面也会自己闪一下。
      if (!p && msg.allowCrossSite !== false) p = await readRecentPending(30 * 1000)
      if (!p || p.prompted) return { ok: true, verdict: null }
      const payload = { host: p.host, url: p.url, username: p.username, secret: p.secret }
      const verdict = await applyVerdict(await classifySubmission(p), payload)
      if (!verdict || ['none', 'same', 'saved'].includes(verdict.action)) {
        await clearPending(p.host)
        return { ok: true, verdict: null }
      }
      await writePending({ ...p, prompted: true })
      return { ok: true, verdict, payload }
    }
    case 'DISMISS': {
      await clearPending(msg.host)
      return { ok: true }
    }
    // popup 自检：这个标签页（含子框架）到底有没有注入 content script。
    // 扩展 reload 之后旧标签页不会重新注入，此时填充和保存都毫无反应，
    // 而用户从界面上完全看不出区别 —— 这条就是给那种情况一个明确答案。
    case 'PING_TAB': {
      const [tab] = await chrome.tabs.query({ active: true, currentWindow: true })
      if (!tab?.id) return { ok: false, error: '找不到当前标签页' }
      const url = tab.url || tab.pendingUrl || ''
      if (isNoInjectUrl(url)) {
        return { ok: false, blocked: true, error: noInjectReason(url) }
      }
      // 读 window 上的字段而不是 <html> 的 data-* 属性：
      // content script 和 executeScript 共享同一个 isolated world。
      // 往 documentElement 写属性会惊动监听根节点变化的框架（整页重渲染，
      // 表现为页面闪一下），所以注入标记一律不落在 DOM 上。
      const probe = (allFrames) => chrome.scripting.executeScript({
        target: { tabId: tab.id, allFrames },
        func: () => window.__qdVaultVersion || '',
      })
      let frames
      try {
        frames = await probe(true)
      } catch {
        // 页面里如果嵌了「别的扩展」的 iframe（很多扩展会往页面塞自己的
        // frame），allFrames 会整批失败并抛 "different extension"。
        // 主框架通常是干净的，降级再试一次 —— 别因为一个 iframe
        // 就把结论说成「这个页面没注入」。
        try {
          frames = await probe(false)
        } catch (e) {
          return { ok: false, blocked: true, error: describeInjectError(e) }
        }
      }
      const versions = [...new Set(frames.map((f) => f.result).filter(Boolean))]
      const injectedFrames = frames.filter((f) => !!f.result).length
      return { ok: true, injected: versions.length > 0, versions, injectedFrames, frames: frames.length }
    }
    // popup 的列表。两种作用域：
    //   site（默认）只给当前网页关联的条目 —— 弹层里列一堆别的网站的密码，
    //       既没用又危险，手滑就填进错站。
    //   all  用户开始在搜索框里打字才用：搜索这个动作本身就是跨站找。
    case 'LIST': {
      const host = await activeTabHost()
      if (msg.scope === 'all' || !host) {
        // 没有 host 就没有「关联」可言（chrome:// 之类），只能给全库。
        const data = await api('/vault/list')
        return { ok: true, items: data.items || [], scope: 'all', host }
      }
      const items = await matchByHost(host)
      return { ok: true, items, scope: 'site', host }
    }
    case 'SAVE': {
      const saved = await saveEntry(msg.payload || {})
      // 只清自己这一桶：另一个网站还没确认的提交不能跟着一起没了。
      await clearPending(msg.payload?.host)
      return { ok: true, saved }
    }
    case 'UPDATE': {
      await updateEntry(msg.id, msg.payload || {})
      await clearPending(msg.payload?.host)
      return { ok: true }
    }
    case 'TOUCH': {
      await api('/vault/touch', { method: 'POST', body: { id: msg.id } })
      return { ok: true }
    }
    // popup 点「填充」：把值转给该 tab 的 content script。
    case 'SET_CREDENTIAL': {
      const [tab] = await chrome.tabs.query({ active: true, currentWindow: true })
      if (!tab?.id) return { ok: false, error: '找不到当前标签页' }
      const res = await chrome.tabs.sendMessage(tab.id, { type: 'FILL', credential: msg.credential }).catch(() => null)
      return res || { ok: false, error: '页面未响应，尝试刷新后再试' }
    }
    // popup 点「剪藏当前页到笔记」：取当前页标题/URL/选中文本，POST /vault/clip-note。
    // 和 PING_TAB 一样走 executeScript，权限（activeTab + scripting）已经够，不用动 manifest。
    case 'CLIP_NOTE': {
      const [tab] = await chrome.tabs.query({ active: true, currentWindow: true })
      if (!tab?.id) return { ok: false, error: '找不到当前标签页' }
      const url = tab.url || tab.pendingUrl || ''
      if (isNoInjectUrl(url)) {
        return { ok: false, error: noInjectReason(url) }
      }
      let frames
      try {
        frames = await chrome.scripting.executeScript({
          target: { tabId: tab.id },
          // func 序列化后在页面里执行，必须自包含，不能引用模块作用域的常量/函数。
          func: () => {
            const norm = (s) => String(s || '').replace(/\s+/g, ' ').trim()
            const selection = norm(window.getSelection()?.toString())
            const pageText = norm(document.body?.innerText)
            return {
              title: document.title || '',
              content: (selection || pageText).slice(0, 20000),
              url: location.href || '',
              selection,
            }
          },
        })
      } catch (e) {
        return { ok: false, error: describeInjectError(e) }
      }
      const clip = frames?.[0]?.result
      if (!clip) return { ok: false, error: '读取当前页面内容失败' }
      // api() 统一带 token 头、校验 {code:0}，失败会抛错由外层转成 {ok:false,error}。
      await api('/vault/clip-note', { method: 'POST', body: clip })
      return { ok: true }
    }
    default:
      return { ok: false, error: 'unknown message' }
  }
}

// ---- 协作模式：QuickDock AI 的实时控制通道 ----
//
// QuickDock 侧的 AI 浏览器工具优先打这条通道：它开着，AI 就直接驱动
// 用户正开着的浏览器（带登录态）；没连上就自动落到 QuickDock 自己的
// 无头浏览器。连接语义见 QuickDock 侧 internal/extbridge 的协议注释：
//
//   宿主 → 扩展  {"type":"cmd","id":1,"name":"navigate","args":{...}} / {"type":"ping"}
//   扩展 → 宿主  {"type":"result","id":1,"ok":true,"data":{...}} / {"type":"pong"} / {"type":"hello",...}
//
// 为什么用 WebSocket 而不是轮询：宿主 20s 一拍 ping 既是存活探测，
// 也是 MV3 service worker 的续命流量（Chrome 116+ 活跃 WS 会重置
// 休眠计时器）——没有它，SW 睡 30 秒掉一次线，AI 每次都要等重连。

let ws = null
let wsRetry = 0
let wsTimer = null

async function connectWS() {
  if (ws) return
  const { baseUrl, token } = await getConfig()
  if (!token) return // 浏览器集成没开（没有密钥），这条通道就不该存在
  let socket
  try {
    socket = new WebSocket(`${baseUrl.replace(/^http/, 'ws')}/ext/ws?token=${encodeURIComponent(token)}`)
  } catch {
    scheduleReconnect()
    return
  }
  // 用局部 socket + 身份判断：配置变更时主动换连接，旧 socket 迟到的
  // close/onmessage 不能把新连接清掉或把命令灌进新状态。
  ws = socket
  socket.onopen = () => {
    if (ws !== socket) return
    wsRetry = 0
    wsSend({ type: 'hello', version: 2, ua: navigator.userAgent })
  }
  socket.onmessage = (ev) => { if (ws === socket) void handleWSMessage(ev.data) }
  socket.onclose = () => {
    if (ws !== socket) return
    ws = null
    scheduleReconnect()
  }
  socket.onerror = () => {} // onclose 一定会跟着来，错误处理归它
}

function scheduleReconnect() {
  if (wsTimer) return
  // 指数退避封顶 30s：QuickDock 没开时不要烧电；它一开，最多半分钟内接上。
  const delay = Math.min(30000, 1000 * Math.pow(2, wsRetry++))
  wsTimer = setTimeout(() => {
    wsTimer = null
    void connectWS()
  }, delay)
}

// 选项页保存密钥 / 改端口后立刻重连。
// 冷启动时没密钥，connectWS 会直接 return；不监听 onChanged 的话，
// 用户明明配好了，通道却要等 service worker 重启才建立——表现就是
// 「集成开着、密钥也存了，browser_open 仍返回 headless」。
chrome.storage.onChanged.addListener((changes, area) => {
  if (area !== 'local' || (!changes.qdToken && !changes.qdPort)) return
  const old = ws
  ws = null
  if (old) { try { old.close() } catch { /* CONNECTING 状态 close 会抛，忽略 */ } }
  if (wsTimer) { clearTimeout(wsTimer); wsTimer = null }
  wsRetry = 0
  void connectWS()
})

function wsSend(obj) {
  if (ws && ws.readyState === WebSocket.OPEN) {
    try {
      ws.send(JSON.stringify(obj))
    } catch {
      // 连接正在死：下一条 ping/命令会触发 onclose → 重连。
    }
  }
}

async function handleWSMessage(raw) {
  let msg
  try {
    msg = JSON.parse(raw)
  } catch {
    return
  }
  if (msg.type === 'ping') {
    wsSend({ type: 'pong' })
    return
  }
  if (msg.type !== 'cmd' || !msg.id) return
  try {
    const data = await runCommand(msg.name, msg.args || {})
    wsSend({ type: 'result', id: msg.id, ok: true, data })
  } catch (e) {
    wsSend({ type: 'result', id: msg.id, ok: false, error: e?.message || String(e) })
  }
}

/** 命令分发：名字与 QuickDock 侧 extbridge.Command 的调用点一一对应。 */
async function runCommand(name, args) {
  switch (name) {
    case 'navigate':
      return cmdNavigate(args)
    case 'read':
      return cmdRead(args)
    case 'dom':
      return cmdDom(args)
    case 'eval':
      return cmdEval(args)
    case 'screenshot':
      return cmdScreenshot(args)
    case 'close_tab': {
      const id = Number(args.tabId)
      if (!id) throw new Error('缺少 tabId')
      await chrome.tabs.remove(id)
      return { ok: true }
    }
    case 'tabs': {
      const list = await chrome.tabs.query({})
      return {
        items: list
          .filter((t) => !isNoInjectUrl(t.url))
          .map((t) => ({ id: t.id, title: t.title || '', url: t.url || '', active: !!t.active })),
      }
    }
    default:
      throw new Error('未知命令: ' + name)
  }
}

/** 命令目标标签页：指定 tabId 优先，否则用户当前激活的标签页。 */
async function targetTab(args) {
  if (args?.tabId) {
    try {
      return await chrome.tabs.get(Number(args.tabId))
    } catch {
      // 记录的标签页已经被用户关了：落到当前激活页。
    }
  }
  const [tab] = await chrome.tabs.query({ active: true, currentWindow: true })
  if (!tab?.id) throw new Error('找不到目标标签页')
  return tab
}

/**
 * 等标签页加载完成。
 *
 * resolved 防双发：onUpdated 和先查一次 status 都可能命中 complete，
 * 不挡的话 resolve 两次，Promise 虽然只认第一个，监听器却可能多活一轮。
 */
function waitTabComplete(tabId, timeoutMs = 25000) {
  return new Promise((resolve, reject) => {
    let settled = false
    const done = (tab) => {
      if (settled) return
      settled = true
      cleanup()
      resolve({ tabId: tab.id, url: tab.url || '', title: tab.title || '' })
    }
    const fail = (msg) => {
      if (settled) return
      settled = true
      cleanup()
      reject(new Error(msg))
    }
    const timer = setTimeout(() => {
      // 超时不判死：慢站点加载完之前 AI 也能开始读，把当前状态交回去。
      chrome.tabs
        .get(tabId)
        .then((t) => done(t))
        .catch(() => fail('页面加载超时'))
    }, timeoutMs)
    const onUpdated = (id, info, tab) => {
      if (id === tabId && info.status === 'complete' && tab) done(tab)
    }
    const onRemoved = (id) => {
      if (id === tabId) fail('标签页已被关闭')
    }
    function cleanup() {
      clearTimeout(timer)
      chrome.tabs.onUpdated.removeListener(onUpdated)
      chrome.tabs.onRemoved.removeListener(onRemoved)
    }
    chrome.tabs.onUpdated.addListener(onUpdated)
    chrome.tabs.onRemoved.addListener(onRemoved)
    chrome.tabs.get(tabId).then((t) => {
      if (t.status === 'complete') done(t)
    }).catch(() => fail('标签页不存在'))
  })
}

async function cmdNavigate(args) {
  let url = String(args.url || '').trim()
  if (!url) throw new Error('缺少 url')
  if (!/^https?:\/\//i.test(url)) url = 'https://' + url
  if (args.newTab) {
    const tab = await chrome.tabs.create({ url, active: true })
    return await waitTabComplete(tab.id)
  }
  const t = await targetTab(args)
  await chrome.tabs.update(t.id, { url, active: true })
  return await waitTabComplete(t.id)
}

/** 页面级命令的公共路径：找到目标 tab → 确认可注入 → 发给 content script。 */
async function pageCommand(args, payload, what) {
  const t = await targetTab(args)
  if (isNoInjectUrl(t.url || '')) throw new Error(noInjectReason(t.url))
  const res = await chrome.tabs.sendMessage(t.id, payload).catch(() => null)
  if (!res?.ok) throw new Error(res?.error || `页面未响应（${what}），尝试刷新页面后重试`)
  return { tabId: t.id, ...res }
}

async function cmdRead(args) {
  const r = await pageCommand(args, { type: 'QD_READ' }, '读取页面')
  return { tabId: r.tabId, title: r.title || '', url: r.url || '', text: r.text || '' }
}

async function cmdEval(args) {
  // 扩展 MV3 的 CSP 禁止 eval / new Function，无论站点有没有 CSP 都执行不了。
  // 宿主侧已先拦住不再下发这条命令；这里留着兜底，给后来人一个明确答案。
  throw new Error('协作模式不支持任意脚本（浏览器扩展 CSP 禁止 eval）；请用 dom 命令做 click/fill/read/scroll')
}

/** 结构化 DOM 动作：点、填、读、滚。参数与宿主 browser_dom 一一对应。 */
async function cmdDom(args) {
  const action = String(args.action || '')
  if (!['click', 'fill', 'read', 'scroll'].includes(action)) {
    throw new Error('action 必须是 click/fill/read/scroll')
  }
  const selector = String(args.selector || '')
  const text = String(args.text || '')
  if (action !== 'scroll' && !selector && !text) throw new Error('缺少 selector 或 text')
  if (action === 'fill' && args.value === undefined) throw new Error('fill 缺少 value')
  const r = await pageCommand(args, {
    type: 'QD_DOM',
    action,
    selector,
    text,
    value: args.value === undefined ? '' : String(args.value),
    deltaY: Number(args.deltaY || 0),
  }, '操作页面元素')
  return {
    ok: true,
    tabId: r.tabId,
    action,
    element: r.element || '',
    text: r.text || '',
    value: r.value ?? null,
    scrollY: r.scrollY ?? null,
  }
}

async function cmdScreenshot(args) {
  const t = await targetTab(args)
  if (!t?.id) throw new Error('找不到目标标签页')
  // captureVisibleTab 只能截「激活中的标签页」：目标是后台页时先激活——
  // AI 让截的就是这一页，短暂抢一下焦点是可以预期的副作用。
  if (!t.active) {
    await chrome.tabs.update(t.id, { active: true })
    await new Promise((r) => setTimeout(r, 150)) // 等一次渲染
  }
  const dataUrl = await chrome.tabs.captureVisibleTab(t.windowId, { format: 'png' })
  return {
    tabId: t.id,
    data: String(dataUrl).split(',')[1] || '',
    url: t.url || '',
    title: t.title || '',
  }
}

// SW 每次被唤醒（冷启动）都尝试接通道：已连着就直接返回。
// QuickDock 没开时第一次连接会失败进退避，不阻塞其它消息处理。
void connectWS()

// ---- 首次安装：直接打开设置页，否则用户不知道要去哪配对 ----

chrome.runtime.onInstalled.addListener(async (details) => {
  if (details.reason === 'install') {
    chrome.runtime.openOptionsPage()
    return
  }
  // 升级：不打扰，只确保端口配置还在。
  const cfg = await getConfig()
  if (!cfg.port) await setConfig({ qdPort: DEFAULT_PORT })
})
