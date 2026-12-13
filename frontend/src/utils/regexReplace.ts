/**
 * 正则替换文本里的 $-占位符展开。
 *
 * 只支持 `$1..$99`、`$&`、`$$` 三个——它们是 JS `String.replace` 与 VS Code 的
 * 公共子集，用户从任何一边迁移过来都不会写错。
 *
 * 不支持的写法（`$foo`、`$0`、`${1}`）**原样保留**：正则替换会真的改写文件，
 * 猜错一次就把用户没打算动的 `$` 文本变成空串或别的字符，这种错没法撤销到「刚才那版」。
 *
 * 抽成纯函数是为了能单测：编辑器自身要 DOM，测不了替换语义。
 */
export function expandDollarReplacement(
  repl: string,
  groups: ArrayLike<string | undefined>,
): string {
  if (!repl.includes('$')) return repl
  return repl.replace(/\$(\$|&|\d{1,2})/g, (whole, kind: string) => {
    if (kind === '$') return '$'
    if (kind === '&') return groups[0] ?? ''
    const n = Number(kind)
    // $0 原样保留：JS 的替换串里 $0 不是特殊写法（整段命中是 $&），
    // 按「组 0」展开会让人把 `$0` 当成整段命中用，语义从此两套
    if (n === 0) return whole
    // 越界的 $n 原样留着：用户写了 $9 而实际只有 2 个组，多数是写错了，
    // 悄悄替换成空串会让「替换结果少了一段」这件事很难被发现
    return n < groups.length ? (groups[n] ?? '') : whole
  })
}
