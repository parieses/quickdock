import { describe, expect, it } from 'vitest'
import { expandDollarReplacement } from './regexReplace'

// 正则替换会真的改写文件，这里把每个占位符的边界都钉住：
// 一旦哪天改成「猜一下」，这几个用例会立刻红。
describe('expandDollarReplacement', () => {
  it('没有 $ 时原样返回（连空串也不动）', () => {
    expect(expandDollarReplacement('plain text', ['x', 'a'])).toBe('plain text')
    expect(expandDollarReplacement('', ['x'])).toBe('')
  })

  it('$1 / $2 取对应捕获组', () => {
    const g = ['name: foo', 'foo', 'bar']
    expect(expandDollarReplacement('$2-$1', g)).toBe('bar-foo')
  })

  it('$& 是整段命中', () => {
    expect(expandDollarReplacement('[$&]', ['abc', 'x'])).toBe('[abc]')
  })

  it('$$ 还原成一个字面 $', () => {
    expect(expandDollarReplacement('$1$$$2', ['m', 'a', 'b'])).toBe('a$b')
  })

  it('两位数的组号按两位取，不是 $1 加个 0', () => {
    const g = ['m', ...Array.from({ length: 11 }, (_, i) => `g${i + 1}`)]
    expect(expandDollarReplacement('$10', g)).toBe('g10')
  })

  it('越界的组号原样保留，不静默变空串', () => {
    expect(expandDollarReplacement('$9', ['m', 'a'])).toBe('$9')
  })

  it('非数字写法不动：$foo / ${1} / $0', () => {
    expect(expandDollarReplacement('$foo', ['m'])).toBe('$foo')
    expect(expandDollarReplacement('${1}', ['m', 'a'])).toBe('${1}')
    expect(expandDollarReplacement('$0', ['m', 'a'])).toBe('$0')
  })

  it('参与捕获组为 undefined 时按空串处理', () => {
    expect(expandDollarReplacement('<$2>', ['m', 'a', undefined])).toBe('<>')
  })
})
