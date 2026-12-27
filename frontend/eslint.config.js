// 低噪音 lint 门禁：只盯「类型逃逸 / 裸 console / 模板未使用变量」，
// 不一次性打开全量 recommended，避免历史代码把告警淹没。
import tseslint from 'typescript-eslint'
import pluginVue from 'eslint-plugin-vue'

export default [
  {
    ignores: ['dist/**', 'dist_gz/**', 'bindings/**', 'node_modules/**', 'src/**/*.test.ts'],
  },
  ...pluginVue.configs['flat/essential'],
  {
    files: ['**/*.ts'],
    languageOptions: {
      parser: tseslint.parser,
      parserOptions: { ecmaVersion: 'latest', sourceType: 'module' },
    },
    plugins: { '@typescript-eslint': tseslint.plugin },
    rules: {
      '@typescript-eslint/no-explicit-any': 'warn',
      'no-console': 'warn',
    },
  },
  {
    files: ['**/*.vue'],
    languageOptions: {
      parserOptions: {
        ecmaVersion: 'latest',
        sourceType: 'module',
        parser: tseslint.parser,
        extraFileExtensions: ['.vue'],
      },
    },
    plugins: { '@typescript-eslint': tseslint.plugin },
    rules: {
      '@typescript-eslint/no-explicit-any': 'warn',
      'no-console': 'warn',
      'vue/no-unused-vars': 'warn',
      'vue/multi-word-component-names': 'off',
      // 三个 *Dialogs.vue 刻意共享可变 ctx 上下文对象（emit('saved') 回传），
      // 不是 Vue prop 单向流的误用；强改会牵动几十处交互。
      'vue/no-mutating-props': 'off',
      // @keydown.menu 是 v-menu 指令的自定义修饰符，内置规则不认识。
      'vue/valid-v-on': 'off',
    },
  },
  {
    // logger.ts 是 console 的统一出口，允许直接使用。
    files: ['src/utils/logger.ts'],
    rules: { 'no-console': 'off', '@typescript-eslint/no-explicit-any': 'off' },
  },
]
