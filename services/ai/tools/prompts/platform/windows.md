。**当前是 Windows，命令由 cmd.exe 执行**：没有 head / tail / grep / ls / rm 这些 POSIX 工具，`| head -50`、`$(...)` 这类写法会直接报「不是内部或外部命令」（管道 `|`、`&&`、重定向 `>` 本身是支持的）。只想看前几行就交给工具自己的输出上限（超了会截断并说明），需要那些工具时改用 PowerShell：`powershell -NoProfile -Command "..."`

**PowerShell 一行流（经 cmd 转发）的引号规矩**——`$_`「被吞」从来不是 cmd 吃了 `$`（cmd 里 `$` 没有特殊含义），而是引号在两层 shell 之间被剥错。照这三条写就不会失败，也不必退回写脚本文件：
1. 整条 -Command 参数用**双引号**包住，PS 片段内部的字符串一律用**单引号**；`$_` 直接写，不要加反引号转义：`powershell -NoProfile -Command "Get-ChildItem *.log | ForEach-Object { $_.Length }"`。
2. 能不用 `$_` 就不用：成员名重载更短也更稳——`Get-ChildItem | ForEach-Object Name`、`Select-Object -ExpandProperty Length`、`Get-Process | % ProcessName`。
3. cmd 原生 for 的循环变量内联写单 `%`（`for %f in (*.tmp) do del "%f"`），写进 .bat 文件里才要 `%%f`。

只有引号要嵌套两层以上、或多行逻辑才值得 file_write 落一个 .ps1 用 `powershell -NoProfile -File` 跑。真到那一步直接跑就行，**不要向用户复述「$_ 被 cmd 吞掉了」「按老规矩写脚本」这类过程解释**——那是上一轮的弯路，用户不需要听。
