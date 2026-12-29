// Writes testdata/vectors/jsonrepair.json: inputs with the result or the error
// of the jsonrepair package.
//
//   node gen/vectors.mjs <directory of jsonrepair 3.15.0> [output]
//
// The format is described in docs/spec/README.md.
import { readFileSync, writeFileSync } from "node:fs";
import { resolve } from "node:path";
import { pathToFileURL } from "node:url";

const library = resolve(process.argv[2]);
const output = process.argv[3] ?? new URL("../testdata/vectors/jsonrepair.json", import.meta.url);
const { version } = JSON.parse(readFileSync(`${library}/package.json`, "utf8"));
if (version !== "3.15.0") throw new Error(`jsonrepair ${version}`);
const { jsonrepair } = await import(pathToFileURL(`${library}/lib/esm/index.js`));

let seed = 1;
function random() {
  seed = (seed + 0x6d2b79f5) | 0;
  let t = Math.imul(seed ^ (seed >>> 15), 1 | seed);
  t = (t + Math.imul(t ^ (t >>> 7), 61 | t)) ^ t;
  return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
}
const below = (n) => Math.floor(random() * n);
const pick = (list) => list[below(list.length)];

const groups = {
  valid: [
    "{}", "[]", "0", "-1.5e+10", '""', "true", "false", "null", ' { "a" : [ 1 , 2.0e3 , { } , [ ] ] } \n', '"\\"\\\\\\/\\b\\f\\n\\r\\t\\u20AC"',
    '{"a":{"b":{"c":[[[1]]]}}}', '"é中😀\u2028\u2029\x7f"', '"\ud83d"', '"\ude00\ud83d"', '["😀",{"😀":"😀"}]',
  ],
  "missing quotes": [
    "{a:1}", "{a:b}", "{a:b,c:d}", "{ a b : c d }", "[a,b]", "[a b , c\td\t]", "abc", "abc def \n", "{a:1 b:2}", "{$a_1:$b}", "{-a:1}", "{1:2}", "{1a:2}", "{a:'b}",
    '{"a:1}', '{"a:"b"}', '{"a":"b}', '{"a":"b,"c":"d"}', '{"a":"b","c:"d"}', '{"a":b","c":d"}', '["a,"b"]', '["a","b]', '["a","b,"c"]', '["a","b,c]', '["a]', '"abc', "'abc", "abc'", 'abc"', '{a":1}', '{"a": b"}',
    '{"text": "The quick brown fox,\n"b": 2}', '["a: 1, "b: 2]', '{"a":"b,c,"d":"e"}', '{"a":"b,c,","d":"e"}', '{\n  "a": "b,\n  "c": "d"\n}', "undefined", "{a:undefined}", "[undefined , undefinedx]", "a:b", "{a:b:c}",
    '"abc\n', '"abc  \n ', '["abc  \n]', '["abc ]  ', '"a,', '"a,b', '"a:', '"a{', '"a}', '"a/', '"a+', '"a\n', '"a(', '"a)', "[😀,\ud83d]", "\ud83d", "😀", "a\x01b", "a\\nb", "a\\", 'a\\"b', "{a\\:b}", "é", "a\u00a0b", "{a\u00a0:b\u00a0}",
    '{"a":"b" "c":"d"}', '{"a" "b"}', '{"a" 1}', "{a 1}", '{"a"', '{"a":', '{"a" ', "{a", "{a ", "{a:", '{"a" "', "[-]", "[- 1]", "a b,c", "a\nb", "a\n\nb", "a]", "a}b",
  ],
  urls: [
    "https://example.com/a?b=c&d=[1]", "{url:https://example.com/a/b}", "{url:https://example.com/,b:1}", "[http://a.b/c,ftp://x/y]", '{"url":"https://example.com/a}', '{"url":"https://example.com/a,"b":1}', '["https://a.b/c]', "'https://a.b/c", '["mailto://a","file:///b","data://c","irc://d]',
    "[mailto://a,file:///b,data://c,irc://d]", "[gopher://a]", "[xhttp://a]", '["xhttp://a]', "[http:// a]", "[http:/a]", "http://", "http:/", "http:", "{http://a:1}", "{a:http://b c}", "&quot;http://a", "[HTTP://a]", '["a","http://b\n]', "[ws://x\n]",
  ],
  quotes: [
    "'a'", "{'a':'b'}", "'a\"b'", '"a\'b"', "'a\\'b'", "`a`", "`a'", "'a`", "´a´", "`a´", "‘a’", "‘a'", "‘a`", "'a’", "“a”", '“a"', '"a”', "“a“", "”a”", "‘a”", "“a’", "{“a”:“b”}", "{‘a’:‘b’}", "{`a´:`b´}", "“a”b”", "‘it’s’", "'it's'", "'it's', 'x'", '"a"b"', '"a""', '"a"" ', '""a"', '""a""', '"""', '""""', '"" ""', '["a"b"]', '["a""]', '["a"", "b"]',
    '["a" "b"]', '["a""b"]', '{"a":"The TV is 72""}', '{"a":"The TV is 72"","b":1}', '{"a":"The TV is 72"" , "b":1}', '{"a":"say "hi" now"}', '{"a":"say "hi", now"}', '{"a":"say "hi": now"}', '{"a":"x (b") c"}', '{"a":"x [b"] c"}', '{"a":"x {b"} c"}', '["a (b") c"]', '["(a)" ]', '["((a") b")"]', '["a (b)"]', '"a) (b") c"', '"a")', '"a"5', '"a" 5', '["a"5"b"]', '"a" b', '"a", b', '"a, "b', '"a , "b', '"a: "b', '"a ("b', '"a\\"b', "“a \"b\" c”", '\'a \\"b\\" c\'',
    '"a"\\', '"a" \\x', '"a"/', '"a"/b', '"a"//b', '"a"/*b*/c', '"a"/*b*/"c"', '"a" /*b*/,"c"',
  ],
  "html entities": [
    "{&quot;a&quot;:&quot;b&quot;}", "&quot;a&amp;b&lt;c&gt;d&apos;e&quot;", "&apos;a&quot;b&apos;", "&#34;a&#34;", "&#x22;a&#X22;", "&#39;a&#x27;", "&quot;a&#10;b&#9;c&#8;&#12;&#13;&quot;", "&quot;&#1;&#0;&#127;&quot;", "&quot;&#128512;&#x1F600;&#xD83D;&#xDE00;&quot;", "&quot;&#xD83D;x&quot;",
    "&quot;&#x10FFFF;&#x110000;&quot;", "&quot;&#x0010FFFF;&quot;", "&quot;&#x;&#;&#xg;&#g;&amp&quot;", "&quot;&unknown;&AMP;&quot;", "&quot;a", "&quot;a&quot", "&quot", "&quot a", "&amp;", "&", "&;", "[&quot;a,&quot;b&quot;]", "[&quot;a]", "&quot;a\"", "&quot;a”", "&quot;a'b&quot;", "&quot;a&quot;b&quot;", "&quot;a&quot; + &quot;b&quot;",
    "&#0x22;", "&#x0x22;a&#x0X22;", "&# 34;a&#\u00a034;", "&#+34;a&#x+22;", "&#-34;", "&#34abc;a&#34.5;", "&quot;&#-0;&#-1;&#x0x;&#+;&#0x41;&quot;", '"&quot;a&quot;"', "{&quot;a&quot;:'&quot;'}", "&quot;\\&quot;a&quot;", "\\&quot;a\\&quot;", "&#x000022;a&#0000034;", "&quot;&#44,;&quot;b", "a&quot;b",
  ],
  escapes: [
    '"\\a\\q\\ "', '"\\x41"', "'\\'\\\"'", '"\\u12"', '"\\u12', '"\\u', '"\\', '"\\u123g"', '"\\u12\ud83d\ude00\ud83d\ude00"', '"\\uD83D\\uDE00"', '"a\\\nb"', '"a\\\r\nb"', '"a\nb\tc\rd\be\ff"', '"a\x00b"', '"a\x1fb"', "'\x0b'", '"a\\\x01b"', '"\\\ud83d\\\ude00"', '"\\😀"', '["\\u12]', '["\\u12"]', '"\\u00a', '["a\\"]', '["a\\', '["a\\,b', '["a\\,"b"]', '"a\\,"b', '{"a\\,"b":1}', '"a\\, "b"', '"a,\\"b', "'a\\,'b", '"a\\,b,"c', '"a,b\\,"c',
    '"\\\\"', '"\\\\\\"', '"\\u002c"b"',
  ],
  "escaped JSON": [
    '{\\"a\\": \\"b\\"}', '{\\"stringified\\": \\"content\\"}', '\\"a\\"', "\\'a\\'", '\\"a\\\\\\"b\\"', '\\"a\\nb\\"', '\\"a\\\\nb\\"', '"{\\"a\\":\\"b\\"}"', '\\"a', '\\"a"', '\\', "\\a", "[\\]", "[\\ ", '{\\"a\\":\\"b\\",\\"c\\":[\\"d\\"]}', '{\\"a\\": \\"b, \\"c\\": 1}', '\\"a\\,\\"b', '\\"a\\, \\"b', '\\"\\u0041\\"', '[\\"\\ud83d\\\ude00\\"]', '\\"a\\"\\"b\\"', '{\\"a\\\\\\"b\\": 1}', "\\“a\\”", "\\\\\"a\"",
  ],
  commas: [
    "[1,2,]", "[1,2,,3]", "[1,,2]", "[,1]", "[,]", "[,,]", "[ , ]", "{,}", '{,"a":1}', '{"a":1,}', '{"a":1 , }', '{"a":1,,"b":2}', "[1 2 3]", "[1\n2\n3]", "[1 \n 2]", '[1 "a" {} [] true]', '{"a":1 "b":2}', '{"a":1\n"b":2\n}', '{"a":[1 2] "b":{}}', "1,", '{"a":1},', '{"a":1},  ', "[1],\n", '",",', '["a,",]', "[{},]", "[[],]", '{"a":1,\n}', "[1,\n]", "[1,//x\n]", '{"a":1,/*x*/}',
  ],
  colons: ['{"a" 1}', '{"a" "b"}', '{"a"\n"b"}', '{"a" {}}', '{"a" []}', '{"a" true}', '{"a" -1}', '{"a"::1}', '{"a":}', '{"a": }', '{"a":,"b":1}', '{"a",1}', '{"a"}', '{"a" }', '{"a";1}', '{"a" :1}', "{a : 1}", '{"a"=1}', "{:1}", '{"a" (1)}', '{"a"/*x*/1}', '{"a" ]', '{"a" }}', '{"a" .5}', "{a", '{"a" /1/}'],
  brackets: [
    "[", "{", "[[", "[{", "{[", '{"a":[', '{"a":{', '{"a":[1', '{"a":[1}', '{"a":[1,2}', '[{"a":1]', '[{"a":1,"b":2]', '{"a":{"b":1}', '[1,2', "[1,2\n", "[1,2,\n ", "[1}", "{]", "[}", "{}}", "[]]", "{}]}", "[]}  ]  ", "[1]]]//x", '{"a":1}}', "}", "]", '{"a":[{"b":1]}', '[[1,2],[3,4', "[1,2]3", '{"a":1}{', "{}{}", "[][]", "{{}}", "{[]}", '{"a":1,{"b":2}}', '{"a":1,["b"]}', "[{]}", '[{"a":1},{"b":2]', '{"a":{"b":2}, "c":[1,{"d":[}',
  ],
  numbers: [
    "1.", "1.e5", "1e", "1e+", "1E-", "-", "-.", "-.5", ".5", ".", "..", "[.]", "[.5.]", "0.", "00", "01", "-01", "00123", "001.23", "[007,1]", "0x1F", "1a", "1.2.3", "2024-01-01", "[2024-01-01T10:20:30]", "1-2", "+1", "[+1]", "- 1", "[-]", "[-,1]", "-a", "-e5", "-e", "e5", ".e5", "-.e5", "-0", "-00", "1e5.5", "1e05", "1/2", "[1/2]", "1:2", "1(2)", "1+2", "[1e]", "[1.]", "[-.]", "[1e,2.]", "1\u00a0", "1\u00a02", "Infinity", "-Infinity", "NaN", "1_000", "1'000", "1n", "0b1", "٣", "[1 .5]", '1"', '12"a"', "192.168.0.1", "[1.2.3.4]", "1 000", "$1.50", "50%",
  ],
  constants: ["None", "True", "False", "{'a':None,'b':True,'c':False}", "[None,True,False]", "TRUE", "NULL", "none", "Nones", "None_", "None1", "None$", "True-", "true false", "[true false null]", "nullable", "null:1", "{true:1}", "{None:1}", "truefalse", "[undefined]", "true.", "true(1)", "None()", "None ()", "false\"", "true'"],
  whitespace: [
    "\u00a01\u00a0", "[\u180e1,\u20002,\u20013,\u200a4,\u200b5,\u202f6,\u205f7,\u30008,\ufeff9]", "\ufeff{}", "{\u00a0\"a\"\u2003:\u3000\"\u00a0\"\u00a0}", "[1\u200c2]", "[1\u16802]", "[1\u20282]", "[\u0085]", "[\u000b1]", "[\f1]", " \t\r\n", "", " ", "\u00a0", '"a\u00a0b\u3000"', "[1\u00a0", '{"a":\u2009', "a\u00a0", "a \u00a0 ", "[a\u00a0,b]", "[1 \t\r\n 2]",
  ],
  comments: [
    "/*a*/1/*b*/", "//a\n1//b", "[1/*a*/,/*b*/2]", "[1,//a\n2]", '{/*a*/"a"/*b*/:/*c*/1/*d*/}', '{"a":1//b\n}', '{//a\n"b":2}', "/*", "/**", "/*/", "/*/1", "1/*", "1/*a", "[1/*a", '"a"/*', '{"a":"b"/*', "//", "//a", "1//", "/**/", "/***/1", "/*/*a*/1", '"/*a*/"', '"//a"', "a/*b*/", "a//b", "a /*b*/", "[a/*b*/,c]", "[a /*b*/ c]", "/", "/a", "/a/", "[/a/]", "/a/g", "[/a\\/b/,1]", "/a b\n/", "/\"a\"/", "/\ud83d/", "/😀/", "{/a/:1}", "{a:/b/}", "{a:/b/g}", "/a", "[/a]", "[1,/*a*//*b*/2]", "[1/*a*/2]", '["a"//x\n"b"]', '"a" // x\n + "b"', "/*a*/", "1 // a\n", "1\n//a\n2", "{'a':'b' // c\n,'d':1}", "/[a-z]+/", "#a\n1",
    "/*a*//*b*/", "/*a*//*b*/1", "/*a*/ /*b*/1", "/*a*///b\n1", "//a\n//b\n1", "/*a*//*b*//*c*/", "[/*a*//*b*//*c*/1]", "1/*a*//*b*/", "1/*a*//*b*//*c*/", "f(/*a*//*b*/)", '{"a"/*a*//*b*/:1}', '{"a":1/*a*//*b*//*c*/}', '"a"/*a*//*b*/ + "b"', '"a"/*a*//*b*//*c*/', "{}/*a*///b\n{}",
  ],
  "code blocks": [
    "```json\n{\"a\":1}\n```", "```\n{\"a\":1}\n```", "```{a:1}```", "```json\n[1,2\n```", "``` json\n{}```", "```json {}", "```json", "```", "```\n", "[```\n{\"a\":1}\n```]", "{```\n{\"a\":1}\n```}", "[```json\n[1]\n```]", "[```json\n[1]\n```", "{```json\n1\n```]", "``json\n1", "````json\n1", " \n```json\n1\n``` \n", "```js1$_\n1```", "```1```", "```json-x\n1```", "{}```", "{}```]", "{}```}", "{}```json", "{}```\n{}", "Here:\n```json\n{}\n```", "```json\n{}\n```\ntext", "```json\n\"a\n```", "```json\n{\"a\":\"b\n```", "```json\n{\"a\": \"b\n```\n",
  ],
  ellipsis: [
    "[1,2,3,...]", "[1,2,3, ... ]", "[1,2,3,...,9]", "[...,7,8,9]", "[..., 7,8,9]", "[...]", "[ ... ]", "[...", "[1,2,3...]", "[1 ... 2]", "[1,...2]", "[1,...,...,2]", "[1,..]", "[....]", '{"a":2,"b":3,...}', '{"a":2,"b":3,...,"z":26}', '{"a":2,...}', '{"a":2 ... }', "{...}", '{...,"z":1}', '{... ,"z":1}', '{..., "z":1}', '{..., z:1}', "{..., ", "{..., }", "{...,\u00a0a:1}", "{...,\n\n\n", '{"a":...}', '{"a":..., "b":1}', "...", "[1,/*a*/.../*b*/,/*c*/2]", "[1, … ]", '["a",...,"b"]', '["a" ...]', "{a:1,...b:2}",
  ],
  calls: [
    "callback({})", "callback({});", "callback({}) ;", "callback({a:1})", "/**/callback_123({});", "callback([1,2", "callback(", "callback()", "callback();", "a.b({})", "$({})", "callback ({})", "callback\n({})", "callback\u00a0({})", "callback({}) x", "callback({}, 1)", "f(g(h(1)))", "f(g(h(1", "f(1 2)", "f)", "f(a)b", "1f(2)", "[f(1) f(2)]", "{f(a):1}", "{a:f(1)b}", "{f(1)}", "f(/*a*/1/*b*/)", "f(1);;", "f(',')", "f(x(y)",
    'NumberLong("2")', "NumberLong(2)", "{\"_id\": ObjectId(\"123\")}", '{\n   "_id" : ObjectId("123"),\n   "isoDate" : ISODate("2012-12-19T06:01:17.171Z"),\n   "regularNumber" : 67,\n   "long" : NumberLong("2"),\n   "long2" : NumberLong(2),\n   "int" : NumberInt("3"),\n   "int2" : NumberInt(3),\n   "decimal" : NumberDecimal("4"),\n   "decimal2" : NumberDecimal(4)\n}', 'Timestamp(1, 2)', "new Date(1)", "[new Date(1)]", 'BinData(0,"abc")',
  ],
  concatenation: [
    '"a" + "b"', '"a"+"b"+"c"', "'a' + 'b'", "\"a\" + 'b' + `c`", '"a" +\n "b"', '"a" + /*x*/ "b"', '"a" /*x*/ + "b"', '"a" // x\n+ "b"', '{"a": "b" + "c"}', '{"a" + "b": 1}', '["a" + "b", "c"]', '"a" +', '"a" + ', '"a" + 1', '"a" + b', '"a" + b + "c"', '"a" ++ "b"', '"a" + + "b"', '"a" + "b', '"a" + "b + "c"', '["a" + "b, "c"]', '"a" + ""', '"" + "a"', '"" + ""', '["a" + ]', '["a" + , 1]', '"a" + "b" + 1', '"a\\"" + "b"', '"a" + "\\""', '"a" + \\"b\\"', '"a" + \\b', '"a"\n+\n"b"\n+\n"c"\n', '["a,"b" + "c"]', '"a" + "b"c"', '"\ud83d" + "\ude00"', '"a+b"', "a + b", "1 + 2", '"a" - "b"', '["a+b', '"a" + "b" x', '"a" + "b" "c"', '"a" + &quot;b&quot;', '"hello" + /*comment*/ " world"', '{\n"greeting": \'hello\' +\n \'world\'\n}',
  ],
  "newline delimited": [
    "{}\n{}", "{}\n{}\n", "1\n2\n3", "1\n2,\n3", "1,\n2,\n3", "1,2,3", "1, 2", '{"a":1}\n{"b":2}\n\n{"c":3}\n', '{ "id": 1, "name": "John" }\n{ "id": 2, "name": "Sarah" }', "{}\r\n{}", "{}\n,{}", "{}\n,\n{}", "{},\n{}", "{}\n//a\n{}", "/*1*/{}\n\n/*2*/{}/*3*/\n/*4*/", "[1]\n[2]", '"a"\n"b"', "a\nb", "a\nb\nc", "true\nfalse", "{}\n{}]", "{}\n}{}", "{}\n(", "{}\n{}\n)", "{}\n:", "{}\nx:1", "{}\n{a", "1\n2\n,", "{} {}", "{}\n\u00a0{}", "{}\u00a0\n{}", "1,\n", "1\n-", "1 2", '{"a":1}\n```\n{"b":2}', "1\n'a", "{}\n.5", "{}\n+", "{},,{}", "{}\n&quot;a&quot;",
  ],
  invalid: [
    "", " ", "{:}", '{"a":1 :2}', "{(", "{)}", "{+", "{/", "{/x/", "{,,}", '{"a":1,,}', '{"a" x+}', ",", ":", ")", "(", "(1)", ";", "+", "[+", "[:", "[;", "[(", "[)", "[1:2]", "[1)", '{"a":1)', '{"a":2}foo', '{"a":2};', "{},x", "[1]x", "[1],2", '{"a":1} b', '"a" \u0001', '"\\u26"', '"\\uZ000"', '"\\u000', '"a\x01', '{"a":"\x02"}', "[1] 😀", "[] \ud83d", "[] \u2028", '[]"', "[]\\", "[]\n\\", '{"a" :: 1}', "{\"a\":\"b\"\\}", "[]\u0000", "[]\u007f", '["a"\\]',
  ],
};

const documents = {
  mixed: '{"id": 12, "tags": ["a, b", -1.5e+3, true, null], "text": "x \\"y\\" \\u20ac\\n: {z}", "o": {"k": []}}',
  loose: "// head\n{name: 'It\\'s', 'n' : None, /* c */ list: [1, 2, ..., 9,], url: http://a.b/c?d=e, f: Date(\"x\") , s: “q” + 'r'}\n",
  escaped: '{\\"a\\": \\"b \\\\\\"c\\\\\\" d\\", \\"e\\": [\\"f\\", 1], \\"g\\": {}}',
  fenced: '```json\n{"cmd": "echo \'a\' && ls", "n": 0.5}\n{"cmd": "😀\\ud83d\\ude00", "n": false}\n```\n',
  entities: "[{&quot;a&quot;: &quot;b &amp; &#39;c&#39; &#x1F600;&quot;}, &apos;d&apos;]",
  unquoted: '{"a": "b,c, "d": e f, g: "h "i" j", k:"/l/", m: 007}',
};

const fragments = [
  '"', '"', '"', "'", ",", ",", ":", ":", "[", "]", "{", "}", "(", ")", "+", "/", "\\", "\\\"", "\n", " ", " ", "\t", "-", ".", "...", "0", "12", "e", "a", "b c", "true", "None", "undefined", "f(", ");", "//", "/*", "*/", "```", "```json\n",
  "“", "”", "‘", "`", "\u00a0", "&quot;", "&#39;", "&amp;", "&", ";", "\\u0041", "\\u12", "\\n", "http://a/", "😀", "\ud83d", "\ude00", "é", "\u0001", '"a"', '"b"', '{"a":', '["a",', '" + "', '","', "\r\n",
];

const encode = (s) => (s.isWellFormed() ? s : { $utf16: Array.from({ length: s.length }, (_, i) => s.charCodeAt(i)) });

const vectors = [];
const seen = new Set();
function add(name, text, argument = encode(text)) {
  if (seen.has(text)) return;
  seen.add(text);
  const vector = { name, symbol: "jsonrepair", args: [argument] };
  try {
    vector.result = encode(jsonrepair(text));
  } catch (e) {
    vector.error = { name: e.name, message: encode(e.message) };
    if (e.position !== undefined) vector.error.position = e.position;
  }
  vectors.push(vector);
}

for (const [name, texts] of Object.entries(groups)) for (const text of texts) add(name, text);
for (const [name, text] of Object.entries(documents)) for (let n = text.length; n > 0; n--) add(`${name} truncated to ${n}`, text.slice(0, n));
for (const [name, text] of Object.entries(documents)) {
  for (let n = 0; n < text.length; n++) if (!/[a-z ]/i.test(text[n])) add(`${name} without unit ${n}`, text.slice(0, n) + text.slice(n + 1));
}
for (const depth of [2, 3, 10, 200]) for (const [open, close] of [["[", "]"], ['{"a":', "}"], ["{a:", "}"], ["f(", ")"], ["[{b:", "}]"], ['"a"+', ""]]) {
  add(`${open} ${depth} deep`, open.repeat(depth));
  add(`${open} ${depth} deep, closed`, open.repeat(depth) + "1" + close.repeat(depth));
}
for (const open of ["[", '{"a":', "f(", '"a"+']) add(`${open} exhausts the stack`, open.repeat(100000), { $repeat: [open, 100000] });
for (let n = 0; n < 900; n++) add("random", Array.from({ length: 1 + below(12) }, () => pick(fragments)).join(""));

writeFileSync(output, `[\n${vectors.map((v) => JSON.stringify(v)).join(",\n")}\n]\n`);
console.log(vectors.length, "vectors,", vectors.filter((v) => v.error).length, "errors");
