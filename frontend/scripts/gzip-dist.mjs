// 构建期把 frontend/dist 预压缩成旁路目录 frontend/dist_gz，供生产构建
// //go:embed all:frontend/dist_gz 嵌入（见根目录 asset_production.go）。
//
// 规则：
//   - 可压缩资源写成 <name>.gz（Go 侧按请求路径先查原名、再查原名+.gz）；
//   - 已压缩格式原样拷贝（STORE_EXT），gzip 收益接近 0，白费构建时间；
//   - 每次构建清空重建 dist_gz，避免旧产物残留在二进制里。
//
// 用法：作为 Vite 插件在生产构建的 closeBundle 自动执行；
// 也可手动 `node scripts/gzip-dist.mjs`（或 npm run gzip:dist）重建。
import fs from "node:fs";
import path from "node:path";
import zlib from "node:zlib";
import { fileURLToPath } from "node:url";

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const FRONTEND_DIR = path.resolve(__dirname, "..");
const DIST_DIR = path.join(FRONTEND_DIR, "dist");
const GZ_DIR = path.join(FRONTEND_DIR, "dist_gz");

// 已压缩格式：原样拷贝。woff/woff2 实测几乎无收益（33KB→33KB），wasm 实测收益大
// （869KB→357KB）故不在本表。bcmap/pfb 是文本/二进制字体映射，照常 gzip。
const STORE_EXT = new Set([
  ".png",
  ".jpg",
  ".jpeg",
  ".webp",
  ".gif",
  ".avif",
  ".ico",
  ".woff",
  ".woff2",
  ".mp4",
  ".webm",
  ".mp3",
  ".ogg",
  ".zip",
  ".gz",
  ".br",
  ".zst",
]);

function walk(dir, base = dir, out = []) {
  for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
    const abs = path.join(dir, entry.name);
    if (entry.isDirectory()) {
      walk(abs, base, out);
    } else if (entry.isFile()) {
      out.push(path.relative(base, abs));
    }
  }
  return out;
}

// 增量清理：只 unlink 过期文件、rmdir 空目录，不用 fs.rmSync 递归删目录。
// 某些环境（WorkBuddy 的 safe-delete shim）会把 rmSync(recursive) 劫持成
// 丢回收站，慢且可能失败（Taskfile 里 vite 的 outDir 清理被同一问题坑过）。
function pruneStale(keep) {
  let removed = 0;
  const prune = (dir) => {
    for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
      const abs = path.join(dir, entry.name);
      if (entry.isDirectory()) {
        prune(abs);
        if (fs.readdirSync(abs).length === 0) fs.rmdirSync(abs);
      } else {
        const rel = path.relative(GZ_DIR, abs);
        if (!keep.has(rel)) {
          fs.unlinkSync(abs);
          removed += 1;
        }
      }
    }
  };
  prune(GZ_DIR);
  return removed;
}

export function buildDistGz() {
  if (!fs.existsSync(DIST_DIR)) {
    throw new Error(`[gzip-dist] 找不到 ${DIST_DIR}，请先执行前端构建`);
  }

  fs.mkdirSync(GZ_DIR, { recursive: true });

  const entries = walk(DIST_DIR).map((rel) => {
    const ext = path.extname(rel).toLowerCase();
    const keepRaw = STORE_EXT.has(ext);
    return { rel, keepRaw, outRel: keepRaw ? rel : `${rel}.gz` };
  });

  pruneStale(new Set(entries.map((e) => e.outRel)));

  let rawBytes = 0;
  let outBytes = 0;
  let stored = 0;

  for (const { rel, keepRaw, outRel } of entries) {
    const content = fs.readFileSync(path.join(DIST_DIR, rel));
    rawBytes += content.length;

    const outAbs = path.join(GZ_DIR, outRel);
    fs.mkdirSync(path.dirname(outAbs), { recursive: true });

    if (keepRaw) {
      fs.writeFileSync(outAbs, content);
      outBytes += content.length;
      stored += 1;
    } else {
      const gz = zlib.gzipSync(content, { level: 9 });
      fs.writeFileSync(outAbs, gz);
      outBytes += gz.length;
    }
  }

  return { files: entries.length, stored, rawBytes, outBytes };
}

/**
 * Vite 插件：仅生产构建（vite build --mode production）在 closeBundle 末尾
 * 重新生成 dist_gz。放在 vite 管线内是为了避免「单独 vite build 后 dist_gz
 * 过期却仍被生产 Go 构建嵌进去」。
 */
export default function gzipDistPlugin() {
  let production = false;
  return {
    name: "gzip-dist",
    apply: "build",
    configResolved(config) {
      production = config.mode === "production";
    },
    closeBundle() {
      if (!production) return;
      const r = buildDistGz();
      const mb = (n) => (n / 1048576).toFixed(2);
      console.log(
        `[gzip-dist] ${r.files} 文件（原样 ${r.stored}）${mb(r.rawBytes)}MB → ${mb(r.outBytes)}MB`
      );
    },
  };
}

// 直接以脚本方式运行时执行（被 Vite 当插件 import 时不触发）。
if (process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  const r = buildDistGz();
  const mb = (n) => (n / 1048576).toFixed(2);
  console.log(
    `[gzip-dist] ${r.files} 文件（原样 ${r.stored}）${mb(r.rawBytes)}MB → ${mb(r.outBytes)}MB → ${GZ_DIR}`
  );
}
