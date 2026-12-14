// editorTreeWatch.ts — 文件树与「已展开目录」之间的轻量契约。
//
// 树的自动刷新只检测用户真的展开过的目录：全仓递归 scandir 在大型仓库里是
// 几万次 stat，而用户能看到的只有展开的那几层。所以由节点在展开/折叠时把
// 自己的路径登记到这个 registry，树外壳定时只查这些路径。
//
// 单独一个文件而不是写在 EditorTree.vue 里：script setup 不能 export，
// 而 provide/inject 的 key 必须是一个稳定的模块级引用。
import type { InjectionKey } from 'vue'

export interface TreeDirRegistry {
  /** 目录展开时登记（重复登记无副作用） */
  add(path: string): void
  /** 折叠或节点卸载时注销 */
  remove(path: string): void
  /** 当前展开着的目录路径 */
  paths(): string[]
}

export const TREE_DIR_REGISTRY: InjectionKey<TreeDirRegistry> = Symbol('editor-tree-dirs')
