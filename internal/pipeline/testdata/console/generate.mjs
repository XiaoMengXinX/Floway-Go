// Writes console.json: what Node's console prints for a list of arguments. Run
// it with Node 26 or later from this directory: node generate.mjs
//
// JSON has no form for some values. {"$": "undefined"}, {"$": "-0"},
// {"$": "NaN"}, {"$": "Infinity"}, {"$": "bigint", "of": text},
// {"$": "bytes", "of": [...]}, {"$": "date", "of": text},
// {"$": "error", "of": message, "cause": value}, {"$": "stream"} and
// {"$": "map", "of": pairs} stand for them.
import { writeFileSync } from 'node:fs'
import { formatWithOptions } from 'node:util'

class ResourceHandle {
  get [Symbol.toStringTag]() { return 'Resource' }
}

const decode = v => {
  if (Array.isArray(v)) return v.map(decode)
  if (v === null || typeof v !== 'object') return v
  switch (v.$) {
    case undefined: {
      const object = {}
      for (const [key, value] of Object.entries(v)) {
        Object.defineProperty(object, key, { value: decode(value), enumerable: true, configurable: true, writable: true })
      }
      return object
    }
    case 'undefined': return undefined
    case '-0': return -0
    case 'NaN': return NaN
    case 'Infinity': return Infinity
    case 'bigint': return BigInt(v.of)
    case 'bytes': return new Uint8Array(v.of)
    case 'date': return new Date(v.of)
    case 'stream': return Object.freeze(new ResourceHandle())
    case 'map': return new Map(v.of.map(([a, b]) => [decode(a), decode(b)]))
    case 'error': {
      const error = 'cause' in v ? new Error(v.of, { cause: decode(v.cause) }) : new Error(v.of)
      error.stack = String(error)
      Object.defineProperty(error, 'stack', { enumerable: false })
      return error
    }
  }
}

// A small generator with a fixed seed, so that the file only changes with Node.
let seed = 1
const random = n => {
  seed = (Math.imul(seed, 1103515245) + 12345) & 0x7fffffff
  return (seed >> 8) % n
}
const pick = list => list[random(list.length)]
const words = ['a', '', 'stage', "it's", '"quoted"', `both ' and "`, 'all \' " `', 'back\\slash', 'tab\there', 'line\nbreak',
  'nul\0', '\x1b[31m', '\x7f\x9f', '\ud800', 'x\udc00y', '中文内容', '😀', 'é', 'x'.repeat(30), 'word '.repeat(18), 'two\nlines '.repeat(9)]
const keys = ['a', 'status', 'content-type', 'x.y', '1', '0', 'camelCase', '_u', '$d', '中', '__proto__', "k'", 'x'.repeat(20)]
const value = depth => {
  switch (random(depth > 0 ? 12 : 8)) {
    case 0: return null
    case 1: return random(2) === 0
    case 2: return random(1000)
    case 3: return pick([1.5, -3, 1e21, 1e-7, 123456789012, { $: '-0' }, { $: 'NaN' }, { $: 'Infinity' }, { $: 'bigint', of: '12345678901234567890' }])
    case 4: return pick([{ $: 'undefined' }, { $: 'date', of: '2026-01-02T03:04:05.678Z' }, { $: 'stream' }, { $: 'bytes', of: [1, 2, 255] }])
    case 5: return pick([{ $: 'error', of: 'boom' }, { $: 'error', of: '' }, { $: 'error', of: 'two\nlines' }, { $: 'error', of: 'outer', cause: value(depth - 1) }])
    case 6: case 7: return pick(words)
    case 8: case 9: return Array.from({ length: random(9) }, () => value(depth - 1))
    case 10: return Object.fromEntries(Array.from({ length: random(6) }, () => [pick(keys), value(depth - 1)]))
    default: return { $: 'map', of: Array.from({ length: random(3) }, (_, i) => [i, value(depth - 1)]) }
  }
}
const numbers = n => Array.from({ length: n }, () => random(10 ** (1 + random(5))))
const texts = n => Array.from({ length: n }, () => 'abcdefghijklmnop'.slice(0, 1 + random(14)))

const args = [
  ['msg', { stage: 's' }],
  ['msg', null, { stage: 's' }],
  ['msg', 'plain text', { stage: 's' }],
  ['', { stage: 's' }],
  [{ a: { b: { c: { d: 1 } } } }],
  [{ a: { b: { c: {}, d: [], e: [1] } } }],
  [{ a: { b: { c: { $: 'map', of: [[1, 2]] }, d: { $: 'error', of: 'deep', cause: 'x' }, e: { $: 'error', of: 'deep' } } } }],
  [[[[[1]]]]],
  [{ text: 'y'.repeat(10001) }],
  [{ text: 'y'.repeat(10003) + '\n' }],
  [numbers(7)], [numbers(26)], [numbers(100)], [numbers(101)], [numbers(250)],
  [texts(7)], [texts(40)], [texts(101)], [texts(130)],
  [Array(9).fill('中文')], [['中文', '😀', 'é', 'e\u0301', 'ab', '©', '한글', '👨‍👩‍👧', '\u200bx']],
  [Array.from({ length: 12 }, (_, i) => ({ id: i }))],
  [{ $: 'bytes', of: numbers(120).map(n => n % 256) }],
  [{ list: numbers(30), nested: { list: texts(20) } }],
  [{ $: 'map', of: numbers(103).map((n, i) => [i, n]) }],
  ['done 100%', { stage: 's' }], ['100%% of %', { a: 1 }], ['%s', 'x', { a: 1 }], ['%s and %s', { a: { b: 1 } }], ['a %s b', { $: 'error', of: 'boom' }, { a: 1 }],
  ['%d %d', '0x1f', { a: 1 }], ['%d', ' 12.5e1 '], ['%d', ''], ['%d', 'x'], ['%d', null], ['%d', true], ['%d', { $: '-0' }], ['%d', { $: 'bigint', of: '5' }],
  ['%i', '12.9px'], ['%i', '0x1F'], ['%i', -3.7], ['%i', '-0'], ['%i', 'x'], ['%f', '1.5e3z'], ['%f', '-Infinity!'], ['%f', '.5'], ['%f', {}],
  ['%j', { a: [1, { $: 'undefined' }], b: { $: 'undefined' }, c: 'x', d: { $: 'date', of: '2026-01-02T03:04:05.678Z' }, e: { $: 'error', of: 'm' } }], ['%j', { $: 'undefined' }],
  ['%O|', { a: { b: { c: { d: 1 } } } }], ['%o', { a: { b: { c: { d: 1 } } } }], ['%c styled', 'color: red', { a: 1 }],
  ['/path%2Fx%d0%c3%a9%%', { stage: 's' }], ['%x %s', 'v'], ['%', { a: 1 }], ['%s%', 'v'], ['%s %s', 'v'],
]
while (args.length < 300) args.push(['m', Object.fromEntries(Array.from({ length: 1 + random(5) }, () => [pick(keys), value(4)]))])

const cases = args.map(list => {
  const decoded = list.map(decode)
  return JSON.stringify({ args: list, plain: formatWithOptions({}, ...decoded), colored: formatWithOptions({ colors: true }, ...decoded) })
})
writeFileSync(new URL('console.json', import.meta.url), `[\n${cases.join(',\n')}\n]\n`)
