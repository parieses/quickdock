// zh-CN 文案字典：按功能域拆在 zh-CN/ 下，本文件只做汇总。
// 导出仍是单个扁平对象（key 不带命名空间，调用方 t('key') 不变）。
// 新增文案按域加进对应文件；messages.check.mjs 仍从这个入口整份加载。
import common from './common'
import ai from './ai'
import workspace from './workspace'
import notes from './notes'
import todo from './todo'
import script from './script'
import monitor from './monitor'
import download from './download'
import netdisk from './netdisk'
import ssh from './ssh'
import git from './git'
import editor from './editor'
import env from './env'
import reading from './reading'
import security from './security'
import plugin from './plugin'
import ops from './ops'
import dashboard from './dashboard'
import mail from './mail'

export default {
  ...common,
  ...ai,
  ...workspace,
  ...notes,
  ...todo,
  ...script,
  ...monitor,
  ...download,
  ...netdisk,
  ...ssh,
  ...git,
  ...editor,
  ...env,
  ...reading,
  ...security,
  ...plugin,
  ...ops,
  ...dashboard,
  ...mail,
}
