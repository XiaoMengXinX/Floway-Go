// Writes unicode_sets.json.gz: the code point set of every property escape
// Node accepts, the strings of the properties of strings and the case
// equivalences of flag i, all taken from Node itself.
//
//   node gen/unicode_sets.mjs <dir>
//
// The directory holds PropertyAliases.txt, PropertyValueAliases.txt,
// emoji-sequences.txt and emoji-zwj-sequences.txt. They only supply candidates
// and must match process.versions.unicode.
import { readFileSync, writeFileSync } from "node:fs";
import { gzipSync } from "node:zlib";

const ucd = process.argv[2];
const fields = (file) =>
  readFileSync(`${ucd}/${file}`, "utf8")
    .split("\n")
    .map((line) => line.replace(/#.*/, "").trim())
    .filter(Boolean)
    .map((line) => line.split(";").map((field) => field.trim()));

const scalars = [];
for (let c = 0; c < 0x110000; c++) if (c < 0xd800 || c > 0xdfff) scalars.push(String.fromCodePoint(c));
const text = scalars.join("");
const surrogates = Array.from({ length: 0x800 }, (_, i) => 0xd800 + i);

function members(escape) {
  const ranges = [];
  const add = (from, to) => {
    const last = ranges.length - 1;
    if (last > 0 && ranges[last] === from - 1) ranges[last] = to;
    else ranges.push(from, to);
  };
  const single = new RegExp(`^${escape}$`, "u");
  const addSurrogates = () => {
    for (const c of surrogates) if (single.test(String.fromCharCode(c))) add(c, c);
  };
  let surrogatesAdded = false;
  for (const [run] of text.matchAll(new RegExp(`${escape}+`, "gu"))) {
    const from = run.codePointAt(0);
    const tail = run.charCodeAt(run.length - 1);
    const to = tail >= 0xdc00 && tail < 0xe000 ? run.codePointAt(run.length - 2) : tail;
    if (!surrogatesAdded && to > 0xdfff) {
      surrogatesAdded = true;
      if (from < 0xd800) {
        add(from, 0xd7ff);
        addSurrogates();
        add(0xe000, to);
        continue;
      }
      addSurrogates();
    }
    add(from, to);
  }
  if (!surrogatesAdded) addSurrogates();
  return ranges;
}

const sets = [];
const setIndex = new Map();
function lookup(escape) {
  try {
    new RegExp(escape, "u");
  } catch {
    return undefined;
  }
  return addSet(members(escape));
}

function addSet(ranges) {
  let previous = 0;
  const deltas = JSON.stringify(ranges.map((c) => [c - previous, (previous = c)][0]));
  if (!setIndex.has(deltas)) {
    setIndex.set(deltas, sets.length);
    sets.push(JSON.parse(deltas));
  }
  return setIndex.get(deltas);
}

function collect(names, prefix) {
  const found = {};
  for (const name of names) {
    const index = /^\w+$/.test(name) ? lookup(`\\p{${prefix}${name}}`) : undefined;
    if (index !== undefined) found[name] = index;
  }
  return found;
}

const lines = scalars.join("\n");
const hex = (c) => `\\u{${c.toString(16)}}`;

// foldings returns the simple case folding of every character that has one, as
// from, to, from, to, ..., and the code units that have equivalents with flag
// iu but none with flag i alone.
function foldings() {
  const cased = scalars.filter((c) => /[\p{Cased}\p{CWCM}\p{CWCF}]/u.test(c));
  const casedLines = cased.join("\n");
  const equivalents = (source, flags) => [...casedLines.matchAll(new RegExp(`^${source}$`, flags))].map(([c]) => c);
  const fold = [];
  const unfoldedUnits = [];
  for (const c of cased) {
    const source = hex(c.codePointAt(0));
    const unicode = equivalents(source, "gimu");
    const units = c.length === 1 ? equivalents(`\\u${c.charCodeAt(0).toString(16).padStart(4, "0")}`, "gim") : [];
    if (units.some((d) => !unicode.includes(d))) throw new Error(`${source} has equivalents with flag i only`);
    if (unicode.length === 1) continue;
    // V8 folds the characters of \q{} but does not close a single one over its
    // equivalents, so it matches nothing but its folding.
    const [target, ...others] = unicode.filter((d) => new RegExp(`^[\\q{${source}}]$`, "iv").test(d));
    if (target === undefined || others.length > 0) throw new Error(`no folding of ${source}`);
    if (target !== c) fold.push(c.codePointAt(0), target.codePointAt(0));
    if (units.length === 1) unfoldedUnits.push(c.charCodeAt(0));
  }
  return { fold, unfoldedUnits };
}

function stringProperties() {
  const candidates = [...fields("emoji-sequences.txt"), ...fields("emoji-zwj-sequences.txt")]
    .filter(([sequence]) => sequence.includes(" "))
    .map(([sequence]) => String.fromCodePoint(...sequence.split(" ").map((c) => parseInt(c, 16))));
  const found = {};
  const names = ["Basic_Emoji", "Emoji_Keycap_Sequence", "RGI_Emoji_Modifier_Sequence", "RGI_Emoji_Flag_Sequence", "RGI_Emoji_Tag_Sequence", "RGI_Emoji_ZWJ_Sequence"];
  for (const name of names) {
    const whole = new RegExp(`^\\p{${name}}$`, "v");
    const characters = [...lines.matchAll(new RegExp(`^\\p{${name}}$`, "gmv"))].map(([c]) => c.codePointAt(0));
    found[name] = { set: addSet(characters.flatMap((c) => [c, c])), strings: candidates.filter((s) => whole.test(s)) };
  }
  const all = new RegExp("^\\p{RGI_Emoji}$", "v");
  for (const s of candidates) {
    if (all.test(s) !== names.some((name) => found[name].strings.includes(s))) throw new Error(`RGI_Emoji is no union at ${s}`);
  }
  return found;
}

const values = fields("PropertyValueAliases.txt");
const namesOf = (property) => values.filter(([p]) => p === property).flatMap(([, ...names]) => names);
const generalCategory = collect(namesOf("gc"), "gc=");
const binaryNames = ["Any", "ASCII", "Assigned", ...fields("PropertyAliases.txt").flat()];

writeFileSync(
  new URL("../unicode_sets.json.gz", import.meta.url),
  gzipSync(
    JSON.stringify({
      unicode: process.versions.unicode,
      generalCategory,
      script: collect(namesOf("sc"), "sc="),
      scriptExtensions: collect(namesOf("sc"), "scx="),
      binary: collect(binaryNames.filter((name) => !(name in generalCategory)), ""),
      strings: stringProperties(),
      ...foldings(),
      sets,
    }),
    { level: 9 },
  ),
);
