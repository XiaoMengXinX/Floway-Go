// Writes testdata/corpus.json.gz: patterns with the error or the matches that
// Node reports for them.
//
//   node gen/corpus.mjs [seed] [count] [output]
//
// Each entry is [pattern, flags, error] or [pattern, flags, [[subject,
// lastIndex, match], ...]], where match is null or [offsets, names]: the start
// and end of each group (-1 if undefined) and the names of the named groups in
// order of first appearance with their text. A string with lone surrogates is
// written as an array of code units.
import { writeFileSync } from "node:fs";
import { gzipSync } from "node:zlib";
import vm from "node:vm";

let seed = Number(process.argv[2] ?? 1);
const count = Number(process.argv[3] ?? 6000);
const output = process.argv[4] ?? new URL("../testdata/corpus.json.gz", import.meta.url);

function random() {
  seed = (seed + 0x6d2b79f5) | 0;
  let t = Math.imul(seed ^ (seed >>> 15), 1 | seed);
  t = (t + Math.imul(t ^ (t >>> 7), 61 | t)) ^ t;
  return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
}
const below = (n) => Math.floor(random() * n);
const pick = (list) => list[below(list.length)];
const chance = (p) => random() < p;

const flagSets = ["", "", "", "", "i", "i", "u", "u", "iu", "v", "v", "iv", "m", "s", "g", "y", "gy", "im", "is", "gu", "yu", "d", "yv", "dgimsuy"];
const literals = [
  ..."abcxyzkKsSqupdwAB019-_ ,:=!&~#%@<>/\"'`;", "\n", "\r", "\u2028", "\u00a0", "\0",
  "é", "É", "ß", "ẞ", "ſ", "\u212a", "İ", "ı", "σ", "ς", "Σ", "µ", "μ", "ǅ", "Ω", "\u2126", "中", "\ufeff",
  "😀", "😁", "𐐀", "𐐨", "\ud83d", "\ude00", "\u0277", "\ua7dd", "\uab4b", "\uab6c", "\u{1df40}", "\u{1df41}", "\u{1df95}",
];
const properties = [
  "L", "Lu", "Ll", "Letter", "gc=Nd", "General_Category=Lu", "Script=Greek", "sc=Latn", "scx=Han", "scx=Deva", "Any", "ASCII", "Assigned",
  "Cn", "Emoji", "Emoji_Presentation", "Alphabetic", "Uppercase", "Lowercase", "White_Space", "ID_Start", "Extended_Pictographic",
  "RGI_Emoji", "Basic_Emoji", "Emoji_Keycap_Sequence", "RGI_Emoji_Flag_Sequence", "Script=Seal",
  "lu", "Foo", "", "=", "Script", "Script=", "Script=Foo", "gc=Greek", "sc=Lu", "Block=Greek", "L u", "Lu=", "isGreek", "Hex", "space",
];
const names = ["n", "m", "$", "_a1", "é", "\\u0061", "\\u{62}", "𐐀", "\\ud801\\udc00", "1", "", "a-b", "a b", "\\u{110000}", "\\x61", "\u{1df40}"];

const escapes = [
  ..."dDsSwWbBtnvfr".split("").map((c) => "\\" + c),
  "\\0", "\\00", "\\01", "\\1", "\\2", "\\3", "\\7", "\\8", "\\9", "\\10", "\\12", "\\18", "\\101", "\\377", "\\400", "\\777", "\\99999",
  "\\x", "\\x4", "\\x41", "\\xg1", "\\u", "\\u004", "\\u0041", "\\u{41}", "\\u{1F600}", "\\u{110000}", "\\u{}", "\\u{41", "\\u{0000000061}",
  "\\ud83d\\ude00", "\\ud83d", "\\ude00", "\\ud83d\\u0041", "\\uA7DD", "\\u017f",
  "\\cA", "\\ca", "\\c", "\\c1", "\\c_", "\\c*", "\\k", "\\k<", "\\k<n>", "\\k<m>", "\\k<n", "\\k{n}", "\\q", "\\q{a}", "\\-", "\\_", "\\a", "\\z", "\\A", "\\Z",
  ..."^$\\.*+?()[]{}|/&!#%,:;<=>@`~ \"'".split("").map((c) => "\\" + c), "\\é", "\\😀", "\\\n", "\\\u2028",
];
const quantifiers = ["*", "+", "?", "*?", "+?", "??", "{2}", "{1,2}", "{0,1}?", "{1,}", "{0}", "{2,1}", "{,2}", "{a}", "{1", "{1,", "{", "{ 1}", "**", "+*", "{1}{2}", "?+", "{99999999999}", "{0,99999999999}", "{99999999999,1}", "{4294967296}"];

function property() {
  return `\\${pick("ppP")}${chance(0.95) ? `{${pick(properties)}}` : pick(["", "L", "{L", "{L=", "{Lu}"])}`;
}

function classAtom(flags, depth) {
  const r = random();
  if (r < 0.55) return pick(literals);
  if (r < 0.75) return pick(escapes);
  if (r < 0.82) return property();
  if (flags.includes("v")) {
    if (r < 0.9 && depth < 3) return characterClass(flags, depth + 1);
    if (r < 0.96) return `\\q{${Array.from({ length: 1 + below(3) }, () => Array.from({ length: below(4) }, () => (chance(0.9) ? pick(literals) : pick(escapes))).join("")).join("|")}}`;
    return pick(["(", ")", "|", "{", "}", "&&", "--", "!!", "&", "^", "^^"]);
  }
  return pick(["[", "^", "-", ".", "(", ")", "|", "{", "*", "$", "&&", "--"]);
}

function characterClass(flags, depth = 0) {
  let out = "[" + (chance(0.25) ? "^" : "");
  const operator = flags.includes("v") && chance(0.4) ? pick(["&&", "--"]) : "";
  for (let n = below(5); n > 0; n--) {
    out += classAtom(flags, depth);
    if (chance(0.2)) out += "-" + (chance(0.85) ? classAtom(flags, depth) : "");
    if (operator && n > 1 && chance(0.95)) out += operator;
  }
  return out + (chance(0.98) ? "]" : "");
}

function group(flags, depth) {
  const open = pick(["(", "(", "(", "(?:", "(?:", "(?=", "(?!", "(?<=", "(?<!", "named", "named", "modifier", "odd"]);
  const prefix =
    open === "named" ? `(?<${chance(0.75) ? pick(["n", "m"]) : pick(names)}${chance(0.97) ? ">" : ""}`
    : open === "modifier" ? pick(["(?i:", "(?-i:", "(?s:", "(?m:", "(?i-s:", "(?ms-i:", "(?ims:", "(?ii:", "(?i-i:", "(?-:", "(?--i:", "(?i-:", "(?i", "(?i=", "(?i<n>", "(?i)", "(?u:", "(?g:"])
    : open === "odd" ? pick(["(?", "(?#", "(?P<n>", "(?>", "(?<", "(?<=", "(?z:", "(?'n'", "(*", "(?|"])
    : open;
  return prefix + disjunction(flags, depth + 1) + (chance(0.98) ? ")" : "");
}

function term(flags, depth) {
  const r = random();
  let atom;
  if (r < 0.4) atom = pick(literals);
  else if (r < 0.48) atom = ".";
  else if (r < 0.62) atom = pick(escapes);
  else if (r < 0.66) atom = property();
  else if (r < 0.8) atom = characterClass(flags);
  else if (r < 0.95 && depth < 4) atom = group(flags, depth);
  else if (r < 0.98) atom = pick(["^", "$", "\\b", "\\B"]);
  else atom = pick([")", "]", "}", "{", "[", "\\", "*"]);
  return atom + (chance(0.3) ? pick(quantifiers.slice(0, chance(0.85) ? 11 : undefined)) : "");
}

function disjunction(flags, depth = 0) {
  let out = "";
  do {
    for (let n = below(depth ? 4 : 5); n > 0; n--) out += term(flags, depth);
  } while (chance(0.25) && (out += "|"));
  return out;
}

// Patterns of a few characters only, so that groups, references, lookbehinds and
// case folding take part in matches.
const focusedNames = ["a", "a", "b", "b", "c", "\\u0061", "\\u{62}", "a\\u003e", "b\\u{3e}"];
const focusedQuantifiers = ["*", "+", "?", "*?", "+?", "??", "{0}", "{1}", "{2}", "{2,}", "{1,2}", "{0,2}?", "{00}", "{01}", "{01,02}", "{0,01}", "{01,}", "{002}", "{010}", "{1,02}?", "{2,01}", "{,1}", "{1, 2}", "{+1}", "{0x1}"];
const focusedWords = ["a", "a", "b", "b", "ab", "aab", "ba", "bab", "abb", "A", "aB", "s", "ſ", "k", "ß", "ẞ", "sß", "\u{1df95}", "ɷ", "\ua7dd", "😀", "a😀", "😁", "\\ud83d", "\\ude00", "\\u{1f600}", "é"];
const focusedFlags = ["", "", "", "i", "u", "v", "iu", "iv", "m", "s", "g", "y", "gu", "yu", "gyv"];

function focusedAtom(flags, depth) {
  const r = random();
  if (r < 0.35) return pick(focusedWords.slice(0, chance(0.6) ? 9 : undefined));
  if (r < 0.42) return ".";
  if (r < 0.5) return pick(["[ab]", "[^a]", "[^]", "[]", "[b-ß]", "[s-t]", "\\w", "\\W", "[\\Wa]", "[^\\W]", "[()]", "[\\]([]"]);
  if (r < 0.55 && flags.includes("v")) return pick(["[\\q{ab|a|b}]", "[\\q{aab|ab|b|}]", "[\\q{A}]", "[\\q{ſs|ẞ}]", "[\\q{ab|b}--b]", "[\\q{AB|a}&&\\q{ab|A}]", "[[a-z]--\\q{K}]", "[^\\q{a}]", "\\p{RGI_Emoji}", "[\\q{😀|a😀}]"]);
  if (r < 0.62) return `\\${1 + below(4)}`;
  if (r < 0.74) return `\\k<${pick(focusedNames.slice(0, 7 + below(3)))}>`;
  if (r < 0.8 || depth > 3) return pick(["^", "$", "\\b", "\\B"]);
  const open = pick(["(", "(", "(?:", "(?:", "(?=", "(?!", "(?<=", "(?<=", "(?<!", "named", "named", "named", "named", "(?i:", "(?-i:", "(?m:", "(?s-i:", "(?i-ms:"]);
  return `${open === "named" ? `(?<${pick(focusedNames)}>` : open}${focused(flags, depth + 1)})`;
}

function focused(flags, depth = 0) {
  let out = "";
  do {
    for (let n = below(4); n > 0; n--) {
      const atom = focusedAtom(flags, depth);
      out += atom + (chance(0.25) && !/^(?:\^|\$|\\b)$/i.test(atom) ? pick(focusedQuantifiers) : "");
    }
  } while (chance(depth ? 0.45 : 0.25) && (out += "|"));
  return out;
}

const focusedSubject = () => Array.from({ length: below(5) }, () => pick(["a", "b", "ab", "aab", ...focusedWords.slice(0, 22), "\ud83d", "\ude00", "\n", "(", "K", "S", "\u212a"]).replace(/^\\.*/, "")).join("");

const fixed = [
  "", "a{", "a{,3}", "]", "}", "\\_", "\\8", "\\x", "\\k<x>", "[\\d-x]", "[]", "[^]", "(?=a)*", "(?!a)+", "(?i:a)", "\\p{L}", "(?<n>a)|(?<n>b)",
  "[\\d-\\w]", "[a-\\d]", "[--a]", "[a--]", "[-a]", "[a-]", "[\\c]", "[\\c1]", "[\\c*]", "\\c", "[\\k]", "[\\k](?<n>a)", "[\\B]", "[\\b]", "\\u{3}",
  "(?:a?)*?b", "(?:a*)*", "(z)((a+)?(b+)?(c))*", "(?=(a*))a*b\\1", "(.*?)a(?!(a+)b\\2c)\\2(.*)", "(?<=(\\d+)(\\d+))$", "(?<=\\1(.))b", "(\\2)(\\1)",
  "(?:(?<n>a)|(?<n>b))\\k<n>", "(?<n>a)(?:(?<n>b))", "(?:(?<n>a)|b)(?<n>c)", "((?<n>a)|(?<n>b)|(?<n>c))+", "(?<n>(?<n>a))",
  "^(?:gpt|claude)-[\\w.-]+$", "^claude-(opus|sonnet)-\\d+(-\\d{8})?$", "gpt-4o.*", ".*mini", "^o[134](-mini)?$",
];

const subjects = ["", "a", "ab", "aB cK", "zaacbbbcac", "baaabaac", "abc_019-", "a\nb\r\nc", "😀a😁", "é É ß ẞ ſ \u212a", "σςΣ µμ", "kKsS", "中文 字", "\ud83d\ude00\ud83d", "gpt-4o-mini", "claude-sonnet-4", "1️⃣🇩🇪👩‍💻", "x--y&&z", "\u{1df40}\u{1df41}\ua7dd\u0277\uab4b", "\\c1^]}{"];

const encode = (s) => (s.isWellFormed() ? s : Array.from({ length: s.length }, (_, i) => s.charCodeAt(i)));
const context = vm.createContext({});
const compile = new vm.Script(`regexp = undefined; try { regexp = new RegExp(pattern, flags); error = null } catch (e) { error = e.message }`);
const run = new vm.Script(`regexp.lastIndex = lastIndex; result = regexp.exec(subject)`);

function describe(pattern, flags, extraSubjects) {
  Object.assign(context, { pattern, flags });
  compile.runInContext(context);
  if (context.error !== null) return encode(context.error);
  // The d flag exposes the offsets of the groups.
  context.flags = [...new Set(flags + "d")].sort().join("");
  compile.runInContext(context);
  const matches = [];
  const tried = new Set([pick(subjects), pick(subjects), pick(subjects), Array.from({ length: 1 + below(8) }, () => pick(literals)).join(""), pattern.replace(/[^\w\u0080-\uffff]/g, "").slice(0, 12), ...extraSubjects]);
  for (const subject of tried) {
    const lastIndex = /[gy]/.test(flags) && chance(0.5) ? below(5) : 0;
    Object.assign(context, { subject, lastIndex });
    try {
      run.runInContext(context, { timeout: 100 });
    } catch {
      return undefined;
    }
    const m = context.result;
    matches.push([
      encode(subject),
      lastIndex,
      m && [Array.from(m.indices, (r) => (r ? [...r] : [-1, -1])).flat(), m.groups ? Object.entries(m.groups).map(([k, v]) => [encode(k), v === undefined ? null : encode(v)]) : []],
    ]);
  }
  return matches;
}

const entries = [];
const seen = new Set();
function add(pattern, flags, extraSubjects = []) {
  const key = flags + "/" + pattern;
  if (seen.has(key)) return;
  seen.add(key);
  const outcome = describe(pattern, flags, extraSubjects);
  if (outcome !== undefined) entries.push([encode(pattern), encode(flags), outcome]);
}
for (const pattern of fixed) for (const flags of ["", "i", "u", "v", "gy"]) add(pattern, flags);
for (const atom of [...escapes, ...literals, "\\p{L}", "\\P{L}"]) for (const flags of ["", "iu", "v"]) for (const p of [atom, `[${atom}]`, `[^${atom}-z]`, `(?<n>a)${atom}`]) add(p, flags);
for (const flags of ["gg", "uv", "x", "I", "g ", "dgimsuyy", "ü", "g\ud800", "yig", "vsmigdy"]) add("(", flags), add("a", flags);
while (entries.length < count) {
  const flags = pick(flagSets);
  const pattern = disjunction(flags);
  add(pattern, flags);
}
// Constructs that other engines treat differently from V8.
const quirks = [
  "a{1,0", "a{1,0z", "a{2,1}", "(?:[]?|){4294967296}", "[]{3}", "[^]{2}",
  "a&&b", "::", "a!!b==c", "--", "-/-", "~~``@@", "'\"\"", "a,,b", "<<>>", "[\\-\\&\\!\\~]", "[a\\-z]", "[\\q{\\-|\\&a|b\\!}]", "[\\!--\\!]", "[\\&&&\\&]",
  "[\\S--\\v]", "[\\d-a-z]", "[\\d-a--]", "[\\d--a]", "[\\d---a]", "[a-\\d-z]", "[a-\\d--z]", "[\\d-\\w-z]", "[\\d--]", "[\\W-\\x41-\\x43]",
  "\\P{Any}", "[\\P{Any}^]", "[\\P{Any}]", "[^\\P{Any}]", "[\\P{Any}a-z]", "[\\p{Any}^]",
  "(?=a){3}", "(?=(a)){2,}", "(?=a|.){4294967296}", "(?:){4294967296}", "(?:$){4294967296,}?", "((?:\\b)){9999999999}", "(a\\1{4294967296})", "(?<n>a\\k<n>{4294967296}0)", "(?:a{0}){4294967296}", "(?:(?=(a))){4294967296}\\1", "(?:(?=(a))){0,4294967296}\\1", "(\\1{2}0)",
];
for (const pattern of quirks) for (const flags of ["", "i", "u", "v", "iv", "gy"]) add(pattern, flags);

// Constructs whose meaning depends on the whole pattern, or that other engines
// read differently.
const contextual = [
  "a{01,02}", "a{00}", "a{010}", "a{01}", "a{0,01}", "a{01,}", "a{1,02}?", "^a{02}$", "(?:a{02}){02}",
  "\\k<c>(?<x>(?<c>a))", "(?<x>(a)\\k<c>)(?<c>d)", "(?<x>[()])(?<y>\\k<c>)(?<c>a)", "(?<x>\\()\\k<c>(?<c>a)",
  "(?<a>x)|(?<=z\\k<a>(?<a>y))$", "(?<=(?<a>x)|\\k<a>(?<a>y))$", "(?:(?<a>x)|(?<a>y))\\k<a>", "(?:(?:(?<a>x)|(?<a>y))\\k<a>)+$", "\\k<a>(?:(?<a>x)|(?<a>y))",
  "(?<a\\u003e)", "(?<a\\u003e>x)", "(?<a\\u{3e})", "(?<a>x)\\k<a\\u003e", "(?<a>x)\\k<a\\u{3e}y",
  "(?:(?<a>x)(?<b>y)|(?<a>y)(?<b>z)|(?<a>z)(?<b>x))\\k<b>", "(?:(?<a>x)(?<b>y)|(?<b>y)(?<a>z)|(?<a>z))(?<a>x)",
  "(?!.)", "(?<!^)", "(?<!^)()\\1", "(?<!^)(?:\\1|())", "(?<=.)(?!.)", "\\B(?!.)", "(?!.)$", "(?!.)(?=.)", "",
  "[\\q{a}]", "[\\q{A}b]", "[^\\q{a}]", "[[a-z]--\\q{a}]", "[\\q{ẞs}]", "[\\q{ɷa|b}]", "^(ß.)\\1$", "^(\\u0277)\\1$", "^(ß)\\1$", "(?i:(ɷ)\\1)",
  "(?<=(b|ab|aab))$", "(?<=(bc|c|abc))$", "(?<=([\\q{bc|bbc|c|abc}]))$", "(?<=(b|bc|abc|c))$", "(?<=(b|a[b]|aa[b]))$",
];
const contextualSubjects = ["", "a", "x", "aa", "aaaaaaaaaa", "aad", "ad", "(a", "zyy", "zy", "y", "xx", "yy", "xxyy", "xyy", "yzx", "x>", ">x", "😀", "a😀", "A", "bB", "\u{1df95}s", "ɷ\ua7dd", "ß\u{1df95}", "ßẞ", "aab", "abc", "bbc"];
for (const pattern of contextual) for (const flags of ["", "i", "iu", "v", "iv", "gu", "yv"]) add(pattern, flags, contextualSubjects);
for (let n = 0; n < count; n++) {
  const flags = pick(focusedFlags);
  add(focused(flags), flags, [focusedSubject(), focusedSubject(), focusedSubject()]);
}

writeFileSync(output, gzipSync(entries.map((e) => JSON.stringify(e)).join("\n") + "\n", { level: 9 }));
console.log(entries.length, "entries,", entries.filter(([, , o]) => typeof o === "string").length, "errors");
