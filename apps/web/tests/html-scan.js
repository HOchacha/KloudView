// Finds every value the console writes into HTML without escaping it.
//
// The scan reads app.js, ui.js and components.js, takes each template literal
// that writes markup, and follows every ${...} in it back to where the value
// came from: through ternaries and fallbacks, local variables, the console's
// own functions and their call sites. A value is safe when it ends in a
// literal, a number, escapeHTML, a fixed map, or a helper on SAFE_CALLS. Any
// other value, such as a field of a record the API sent, is a hit.
//
// It reads source text, not a syntax tree, so it errs towards hits: a value it
// cannot trace counts as unsafe. What it does not follow is a write into an
// object or array after the fact (totals[name] = ...); such a value is judged
// by the object it was first given.
import { readFileSync } from "node:fs";

// Helpers outside the scanned files whose output carries no text from their
// arguments: the date formatters print a locale date or "—", formatSpan a
// duration, sortHead a header row whose labels it escapes,
// renderTerminal a screen whose every cell it escapes, URL.createObjectURL a
// blob: URL.
export const SAFE_CALLS = [
  "escapeHTML",
  "formatDateTime",
  "formatDate",
  "formatTime",
  "formatClock",
  "formatWhen",
  "formatSpan",
  "sortHead",
  "Number",
  "Boolean",
  "parseInt",
  "parseFloat",
  "encodeURIComponent",
  "URL.createObjectURL",
  "renderTerminal",
];

// Calls whose output is their input's text: safe exactly when the input is.
const PASS_THROUGH = ["t", "translateLive", "String", "sortRows", "new Set", "new Map", "Object.entries", "Object.keys", "Object.values"];

const FILES = [
  "app.js",
  "ui.js",
  "components.js",
  "runbook-runs.js",
  "power-fencing.js",
  "traffic-switch.js",
  "service-checks.js",
  "dr-failover.js",
  "dr-report.js",
];

export const readSources = () =>
  Object.fromEntries(FILES.map((name) => [name, readFileSync(new URL(`../src/${name}`, import.meta.url), "utf8")]));

// A template that writes markup: a tag, or an attribute it opens. A selector
// such as [data-x="${id}"] is not markup; CSS.escape guards those.
export const writesMarkup = (tpl) =>
  tpl.quasis.some((q) => /<[a-zA-Z\/]|=["']$/.test(q)) && !tpl.quasis.some((q) => /\[[\w-]+=["']$/.test(q));

// "file:line: expression" for each hit in the console's sources, or in
// `sources` ({ "app.js": text, ... }) when given.
export function scan(sources) {
  return scanRaw(sources).map((h) => `${h.file}:${h.line}: ${h.text.replace(/\s+/g, " ")}`);
}

export function scanRaw(sources = readSources()) {
  const files = Object.entries(sources).map(([name, src]) => ({ name, src }));
  for (const file of files) {
    file.templates = templates(file.src);
    file.code = file.templates.masked;
  }
  // name -> definitions; a call resolves to its own file's definition first.
  const definitions = new Map();
  for (const file of files) {
    for (const fn of functionsOf(file)) {
      if (SAFE_CALLS.includes(fn.name)) continue;
      definitions.set(fn.name, [...(definitions.get(fn.name) ?? []), fn]);
    }
  }
  // Several functions may share a name in one file; the nearest one before
  // the use is the one in scope.
  const lookup = (name, file, pos) => {
    const all = definitions.get(name) ?? [];
    const local = all.filter((fn) => fn.file === file);
    const before = local.filter((fn) => fn.paramsOpen < pos);
    return before.at(-1) ?? local[0] ?? all.find((fn) => fn.exported);
  };
  const hits = new Map();
  const memo = new Map();

  // A place in a file, with the calls that led there: each frame names a
  // function and the arguments of the call being followed into it.
  const at = (file, pos, frames = []) => ({ file, pos, frames });
  const near = (where, pos) => ({ ...where, pos });
  let frameIds = 0;
  const enter = (fn, args, caller, mapped = false) => [{ fn, args, caller, mapped, id: ++frameIds }, ...caller.frames].slice(0, 8);

  // The leaves of an expression that can reach the output, each unsafe one
  // returned as { file, pos, text }.
  function check(text, where) {
    const key = `${where.file.name}:${where.pos}:${text}:${where.frames.map((f) => f.id).join(",")}`;
    if (memo.has(key)) return memo.get(key);
    memo.set(key, []);
    const result = leaves(text, where.pos).flatMap(([leaf, pos]) => checkLeaf(leaf, near(where, pos)));
    memo.set(key, result);
    return result;
  }

  function checkLeaf(e, where) {
    const unsafe = [{ file: where.file.name, pos: where.pos, text: e }];
    if (e === "" || /^(['"]).*\1$/s.test(e) || /^-?[\d.]+(e-?\d+)?$/.test(e)) return [];
    if (/^(true|false|null|undefined)$/.test(e) || /^\/.*\/[a-z]*$/s.test(e)) return [];
    if (e.startsWith("`") && skipString(e, 0) === e.length - 1) {
      return templates(e).slice(0, 1).flatMap((tpl) => tpl.exprs.flatMap((x) => check(x.text, near(where, where.pos + x.at))));
    }
    if (/^(!|typeof\b)/.test(e)) return [];
    if (topLevel(e, ["===", "!==", "==", "!=", "<=", ">=", " < ", " > ", " * ", " / ", " % ", " - ", " ** ", " in ", " instanceof "]).length) return [];
    // A call: name(args), with nothing after the closing paren.
    const call = e.match(/^((?:new )?[\w$.]+)\(/);
    const whole = call && closing(e, call[0].length - 1) === e.length - 1;
    const args = whole ? splitArgs(e.slice(call[0].length, -1)) : [];
    if (whole) {
      const name = call[1];
      const argAt = (i) => where.pos + call[0].length + args[i].offset;
      if (SAFE_CALLS.includes(name) || /^Math\.\w+$/.test(name)) return [];
      if (PASS_THROUGH.includes(name)) return args.length ? check(args[0].text, near(where, argAt(0))) : [];
      const fn = lookup(name, where.file, where.pos);
      if (fn) return returnsOf(fn, enter(fn, args.map((a, i) => ({ text: a.text, pos: argAt(i) })), where));
      if (name === "Array.from") return args[1] ? checkCallback(args[1].text, near(where, argAt(1))) : [];
      // receiver.method(args)
      const dot = name.lastIndexOf(".");
      if (dot > 0) {
        const receiver = e.slice(0, dot);
        const method = name.slice(dot + 1);
        const fromReceiver = () => check(receiver, where);
        if (["toFixed", "toPrecision", "toISOString", "has", "includes", "some", "every", "startsWith", "endsWith", "test", "indexOf"].includes(method)) return [];
        if (method === "reduce") return [...(args[1] ? check(args[1].text, near(where, argAt(1))) : []), ...checkCallback(args[0].text, near(where, argAt(0)), true)];
        if (["repeat", "find", "at", "get"].includes(method)) return fromReceiver();
        if (["trim", "toUpperCase", "toLowerCase", "slice", "padStart", "padEnd", "replace", "replaceAll", "split"].includes(method)) return fromReceiver();
        if (method === "join") return fromReceiver();
        if (["map", "flatMap"].includes(method) && args.length) return checkCallback(args[0].text, near(where, argAt(0)), false, { text: receiver, pos: where.pos });
        if (["filter", "slice", "sort", "reverse", "concat"].includes(method)) return fromReceiver();
      }
    }
    // A chained call whose head is not a plain name: a(b).c(d) or [..].join("").
    const tail = trailingCall(e);
    if (tail) {
      const { receiver, method, argsText, argsOffset } = tail;
      if (["toFixed", "toPrecision", "toISOString"].includes(method)) return [];
      if (method === "reduce") {
        const [fn, init] = splitArgs(argsText);
        return [...(init ? check(init.text, near(where, where.pos + argsOffset + init.offset)) : []), ...checkCallback(fn.text, near(where, where.pos + argsOffset + fn.offset), true)];
      }
      if (["join", "trim", "toUpperCase", "toLowerCase", "slice", "filter", "sort", "reverse", "padStart", "padEnd", "repeat", "split"].includes(method)) return check(receiver, where);
      if (["map", "flatMap"].includes(method)) {
        const [fn] = splitArgs(argsText);
        return checkCallback(fn.text, near(where, where.pos + argsOffset + fn.offset), false, { text: receiver, pos: where.pos });
      }
    }
    if (/\.(length|size)$/.test(e)) return [];
    // An immediately called arrow: what its block returns.
    const iife = e.match(/^\(\s*\(\)\s*=>\s*\{/);
    if (iife && e.endsWith(")()")) {
      const open = iife[0].length - 1;
      return returnsIn(where, where.pos + open, where.pos + closing(e, open));
    }
    // An element of a collection: xs[i], xs.find(...)?.[1].
    const index = e.match(/^(.*?)(\?\.)?\[[^\[\]]*\]$/s);
    if (index && index[1] && closing(e, index[1].length + (index[2] ? 2 : 0)) === e.length - 1 && !/^[A-Z][A-Z0-9_]*$/.test(index[1])) {
      return check(index[1], where);
    }
    if (e.startsWith("[") && closing(e, 0) === e.length - 1) {
      return splitArgs(e.slice(1, -1)).flatMap((a) => check(a.text, near(where, where.pos + 1 + a.offset)));
    }
    // A fixed map: SOME_MAP[key], SOME_MAP.key, or an object literal indexed in place.
    if (/^[A-Z][A-Z0-9_]*(\[|\??\.[\w$]+$)/.test(e)) return [];
    if (e.startsWith("({") || e.startsWith("{")) {
      const close = closing(e, e.indexOf("{"));
      const body = e.slice(e.indexOf("{") + 1, close);
      return splitArgs(body).flatMap((entry) => {
        const colon = topLevel(entry.text, [":"])[0];
        return colon ? check(entry.text.slice(colon[0] + 1), near(where, where.pos + e.indexOf("{") + 1 + entry.offset + colon[0] + 1)) : [];
      });
    }
    if (/^[A-Za-z_$][\w$]*$/.test(e)) return checkName(e, where) ?? unsafe;
    // view.label where view came from one of the console's own functions, or
    // extra.head and extra.cell(n) where extra is an object literal here.
    const member = e.match(/^([A-Za-z_$][\w$]*)\??\.([\w$]+)(\(.*\))?$/s);
    if (member && (!member[3] || closing(e, e.length - member[3].length) === e.length - 1)) {
      const sources = sourcesOf(member[1], where);
      const field = sources && fieldOf(sources, member[2], Boolean(member[3]));
      if (field) return field;
    }
    return unsafe;
  }

  // With `accumulates`, the callback is a reducer and its first parameter is
  // the running total that the checked body returns.
  // `receiver` is the collection a named callback is mapped over.
  function checkCallback(fnText, where, accumulates = false, receiver = undefined) {
    const arrow = fnText.match(/^(?:async\s*)?(?:\([^()]*\)|[\w$]+)\s*=>\s*/);
    if (!arrow) {
      if (SAFE_CALLS.includes(fnText)) return [];
      const fn = lookup(fnText, where.file, where.pos);
      if (!fn) return [{ file: where.file.name, pos: where.pos, text: fnText }];
      return returnsOf(fn, receiver ? enter(fn, [receiver], where, true) : []);
    }
    const body = fnText.slice(arrow[0].length);
    const pos = where.pos + arrow[0].length;
    if (body.startsWith("{")) return returnsIn(near(where, pos), pos, pos + body.length);
    if (accumulates) {
      const total = fnText.match(/^\(?\s*([\w$]+)/)[1];
      return leaves(body, pos).filter(([leaf]) => leaf !== total).flatMap(([leaf, p]) => checkLeaf(leaf, near(where, p)));
    }
    return check(body, near(where, pos));
  }

  const returnsOf = (fn, frames = []) => returnExpressions(fn, frames).flatMap((r) => check(r.text, r.where));
  const returnsIn = (where, start, end) => returnsBetween(where, start, end).flatMap((r) => check(r.text, r.where));

  function returnExpressions(fn, frames) {
    if (fn.expression) return [{ text: fn.expression.text, where: at(fn.file, fn.expression.pos, frames) }];
    return returnsBetween(at(fn.file, fn.body[0], frames), fn.body[0], fn.body[1]);
  }

  // Every `return x` directly in [start, end), not in a nested function.
  function returnsBetween(where, start, end) {
    const { file } = where;
    const out = [];
    const nested = file.blocks.filter((b) => b[0] > start && b[1] < end);
    for (const m of file.code.slice(start, end).matchAll(/\breturn\b/g)) {
      const pos = start + m.index;
      if (nested.some((b) => pos > b[0] && pos < b[1])) continue;
      const from = pos + 6;
      const text = file.src.slice(from, statementEnd(file.src, from));
      out.push({ text: text.trim(), where: near(where, from + text.indexOf(text.trim())) });
    }
    return out;
  }

  // The nearest binding of `name` before `where`, as { kind, m }: a regex
  // match whose kind is decl, declared (no value yet), listed, fnparam,
  // callback, destructure or loop.
  function bindingOf(name, where) {
    const before = where.file.code.slice(0, where.pos);
    const n = name.replace(/\$/g, "\\$");
    const candidates = [];
    const find = (re, kind) => {
      let last;
      for (const m of before.matchAll(re)) last = m;
      if (last) candidates.push({ kind, m: last });
    };
    find(new RegExp(`\\b(?:const|let|var)\\s+${n}\\s*=(?!=)`, "g"), "decl");
    find(new RegExp(`\\b(?:let|var)\\s+${n}\\s*;`, "g"), "declared");
    find(new RegExp(`(?:^|[;{})])\\s*${n}\\s*(?:\\+|\\|\\||\\?\\?)?=(?![=>])`, "gm"), "assign");
    find(new RegExp(`,\\s*${n}\\s*=(?![=>])`, "g"), "listed");
    find(new RegExp(`\\bfunction\\s*([\\w$]*)\\s*\\(([^()]*\\b${n}\\b[^()]*)\\)`, "g"), "fnparam");
    find(new RegExp(`(?:\\b(?:const|let)\\s+|,\\s*)([\\w$]+)\\s*=\\s*(?:async\\s*)?\\(([^()]*\\b${n}\\b[^()]*)\\)\\s*=>`, "g"), "fnparam");
    find(new RegExp(`\\(([^()]*\\b${n}\\b[^()]*)\\)\\s*=>|\\b${n}\\s*=>`, "g"), "callback");
    find(new RegExp(`\\b(?:const|let|var)\\s*[\\[{][^=;]*\\b${n}\\b[^=;]*[\\]}]\\s*=`, "g"), "destructure");
    find(new RegExp(`\\bfor\\s*\\(\\s*(?:const|let)\\s+[^;)]*\\b${n}\\b[^;)]*\\s+of\\s`, "g"), "loop");
    if (!candidates.length) return undefined;
    // The binding itself, then every later assignment up to here.
    const bindings = candidates.filter((c) => c.kind !== "assign");
    if (!bindings.length) return undefined;
    let binding = bindings.reduce((a, b) => (b.m.index > a.m.index ? b : a));
    // `function f(a, b = 1)` also reads as `, b = 1`: the parameter list wins.
    const enclosing = bindings.find((c) => c !== binding && c.m.index < binding.m.index && c.m.index + c.m[0].length > binding.m.index);
    if (enclosing) binding = enclosing;
    // `const f = (x) => ...` also matches as a callback; the named form wins.
    const named = bindings.find((c) => c.kind === "fnparam" && c.m.index + c.m[0].length >= binding.m.index + binding.m[0].length - 1);
    return binding.kind === "callback" && named ? named : binding;
  }

  // What `name` holds at `where`; undefined when it cannot be traced, which
  // counts as unsafe.
  function checkName(name, where) {
    const chosen = bindingOf(name, where);
    if (!chosen) return undefined;
    const before = where.file.code.slice(0, where.pos);
    const n = name.replace(/\$/g, "\\$");
    const assigns = [];
    for (const m of before.matchAll(new RegExp(`(?:^|[;{})])\\s*${n}\\s*(?:\\+|\\|\\||\\?\\?)?=(?![=>])`, "gm"))) {
      if (m.index + m[0].length > chosen.m.index + chosen.m[0].length) assigns.push(m.index + m[0].length);
    }
    const rhsAt = (from) => {
      const text = where.file.src.slice(from, statementEnd(where.file.src, from));
      return check(text.trim(), near(where, from + text.indexOf(text.trim())));
    };
    const fromAssigns = assigns.flatMap(rhsAt);
    if (chosen.kind === "listed") {
      const from = chosen.m.index + chosen.m[0].length;
      const text = where.file.src.slice(from, entryEnd(where.file.src, from));
      return [...check(text.trim(), near(where, from + text.indexOf(text.trim()))), ...fromAssigns];
    }
    if (chosen.kind === "decl") {
      const from = chosen.m.index + chosen.m[0].length;
      const text = where.file.src.slice(from, entryEnd(where.file.src, from));
      return [...check(text.trim(), near(where, from + text.indexOf(text.trim()))), ...fromAssigns];
    }
    if (chosen.kind === "fnparam" && chosen.m[1]) {
      const index = splitArgs(chosen.m[2]).findIndex((p) => new RegExp(`^${n}\\b|^[\\[{][^=]*\\b${n}\\b`).test(p.text));
      if (index < 0) return undefined;
      const fn = lookup(chosen.m[1], where.file, chosen.m.index + chosen.m[0].length);
      if (!fn) return undefined;
      // Followed in from a call: that call's argument. Otherwise every call's.
      const frame = where.frames.find((f) => f.fn === fn);
      if (!frame) return [...callSites(fn, index), ...fromAssigns];
      const caller = frame.caller;
      if (frame.mapped) return index > 0 ? fromAssigns : [...check(frame.args[0].text, near(caller, frame.args[0].pos)), ...fromAssigns];
      const arg = frame.args[index];
      if (arg) return [...check(arg.text, near(caller, arg.pos)), ...fromAssigns];
      return [...(fn.defaults[index] ? check(fn.defaults[index], at(fn.file, fn.paramsOpen)) : []), ...fromAssigns];
    }
    if (chosen.kind === "declared") return fromAssigns;
    if (chosen.kind === "destructure") {
      const from = chosen.m.index + chosen.m[0].length;
      const text = where.file.src.slice(from, statementEnd(where.file.src, from));
      const source = { text: text.trim(), where: near(where, from + text.indexOf(text.trim())) };
      const field = /^\s*(?:const|let|var)\s*\{/.test(chosen.m[0]) && fieldOf([source], name, false);
      return [...(field || check(source.text, source.where)), ...fromAssigns];
    }
    // A callback's argument is an element of the collection it is called on.
    if (chosen.kind === "callback" || chosen.kind === "loop") {
      const receiver = chosen.kind === "loop" ? loopSource(where.file.src, chosen.m.index + chosen.m[0].length) : receiverOf(where.file.src, chosen.m.index);
      if (!receiver) return undefined;
      return [...check(receiver.text, near(where, receiver.pos)), ...fromAssigns];
    }
    return undefined;
  }

  // The argument at `index` of every call to `fn` in the scanned files, as
  // { text, where }; xs.map(fn) passes each element of xs.
  function argumentsOf(fn, index) {
    const out = [];
    const { name } = fn;
    const escaped = name.replace(/\$/g, "\\$");
    for (const file of fn.exported ? files : [fn.file]) {
      for (const m of file.code.matchAll(new RegExp(`\\.(?:map|flatMap|forEach|filter)\\(\\s*${escaped}\\s*\\)`, "g"))) {
        if (lookup(name, file, m.index) !== fn) continue;
        // map passes (element, index): the index is a number.
        if (index > 0) continue;
        const receiver = receiverOf(file.src, m.index + m[0].indexOf(name));
        out.push(receiver ? { text: receiver.text, where: at(file, receiver.pos) } : { text: m[0], where: at(file, m.index) });
      }
      for (const m of file.code.matchAll(new RegExp(`(?<![\\w$.])${escaped}\\(`, "g"))) {
        const open = m.index + m[0].length - 1;
        if (fn.file === file && open === fn.paramsOpen) continue;
        if (lookup(name, file, m.index) !== fn) continue;
        const args = splitArgs(file.src.slice(open + 1, closing(file.src, open)));
        if (args[index]) out.push({ text: args[index].text, where: at(file, open + 1 + args[index].offset) });
        else if (fn.defaults[index]) out.push({ text: fn.defaults[index], where: at(fn.file, fn.paramsOpen) });
      }
    }
    return out;
  }

  const callSites = (fn, index) => argumentsOf(fn, index).flatMap((arg) => check(arg.text, arg.where));

  // `field` of the objects `sources` evaluate to: object literals, or what
  // the console's own functions return. Undefined when a source is anything
  // else. With `called`, the field is a function and its result is checked.
  function fieldOf(sources, field, called, depth = 0) {
    const out = [];
    for (const source of sources) {
      for (const [leaf, pos] of leaves(source.text, source.where.pos)) {
        const place = near(source.where, pos);
        const call = leaf.match(/^([\w$]+)\(/);
        const fn = call && closing(leaf, call[0].length - 1) === leaf.length - 1 && lookup(call[1], place.file, pos);
        if (fn && depth < 4) {
          const args = splitArgs(leaf.slice(call[0].length, -1)).map((a) => ({ text: a.text, pos: pos + call[0].length + a.offset }));
          const inner = fieldOf(returnExpressions(fn, enter(fn, args, place)), field, called, depth + 1);
          if (!inner) return undefined;
          out.push(...inner);
          continue;
        }
        if (/^(null|undefined|""|'')$/.test(leaf)) continue;
        if (!leaf.startsWith("{") || closing(leaf, 0) !== leaf.length - 1) return undefined;
        const entry = splitArgs(leaf.slice(1, -1)).find((en) => new RegExp(`^${field}\\s*(:|$)`).test(en.text));
        if (!entry) continue;
        const colon = entry.text.indexOf(":") + 1;
        if (!colon) {
          out.push(...(checkName(field, near(place, pos + 1 + entry.offset + field.length)) ?? [{ file: place.file.name, pos: pos + 1 + entry.offset, text: field }]));
          continue;
        }
        const value = entry.text.slice(colon).trim();
        const valuePos = pos + 1 + entry.offset + colon + (entry.text.slice(colon).length - entry.text.slice(colon).trimStart().length);
        out.push(...(called ? checkCallback(value, near(place, valuePos)) : check(value, near(place, valuePos))));
      }
    }
    return out;
  }

  // The expressions a name was given: a const's value, or the arguments a
  // parameter receives. Undefined for any other binding.
  function sourcesOf(name, where) {
    const binding = bindingOf(name, where);
    if (binding?.kind === "decl" || binding?.kind === "listed") {
      const from = binding.m.index + binding.m[0].length;
      const text = where.file.src.slice(from, entryEnd(where.file.src, from));
      return [{ text: text.trim(), where: near(where, from + text.indexOf(text.trim())) }];
    }
    if (binding?.kind !== "fnparam" || !binding.m[1]) return undefined;
    const fn = lookup(binding.m[1], where.file, binding.m.index + binding.m[0].length);
    const index = splitArgs(binding.m[2]).findIndex((p) => new RegExp(`^${name}\\b`).test(p.text));
    if (!fn || index < 0) return undefined;
    const frame = where.frames.find((f) => f.fn === fn);
    if (frame && !frame.mapped) return frame.args[index] ? [{ text: frame.args[index].text, where: near(frame.caller, frame.args[index].pos) }] : undefined;
    const args = argumentsOf(fn, index);
    return args.length ? args : undefined;
  }

  const lineOf = (name, pos) => files.find((f) => f.name === name).src.slice(0, pos).split("\n").length;
  for (const file of files) {
    for (const tpl of file.templates) {
      if (!writesMarkup(tpl)) continue;
      for (const x of tpl.exprs) for (const hit of check(x.text, at(file, x.at))) hits.set(`${hit.file}:${hit.pos}`, hit);
    }
  }
  return [...hits.values()]
    .map((h) => ({ ...h, line: lineOf(h.file, h.pos) }))
    .sort((a, b) => a.file.localeCompare(b.file) || a.pos - b.pos);
}

// Every template literal in src: its static parts, and each ${} expression
// with its offset.
export function templates(src) {
  const out = [];
  let i = 0;
  let last = "";
  let word = "";
  const regexAfter = new Set([..."(,=:[!&|?{};+-*%<>~^"]);
  const masked = src.split("");
  const comments = [];
  const blank = (from, to) => {
    for (let k = from; k < to; k++) if (masked[k] !== "\n") masked[k] = " ";
  };
  function code(inExpression) {
    let depth = 0;
    while (i < src.length) {
      const c = src[i];
      if (c === "/" && src[i + 1] === "/") {
        const from = i;
        while (i < src.length && src[i] !== "\n") i++;
        blank(from, i);
        comments.push([from, i]);
        continue;
      }
      if (c === "/" && src[i + 1] === "*") {
        const from = i;
        i = src.indexOf("*/", i + 2) + 2 || src.length;
        blank(from, i);
        comments.push([from, i]);
        continue;
      }
      if (c === "'" || c === '"') {
        const from = i;
        i = skipString(src, i) + 1;
        blank(from + 1, i - 1);
        last = c;
        continue;
      }
      if (c === "`") {
        template();
        last = "`";
        continue;
      }
      if (c === "/" && (last === "" || regexAfter.has(last) || ["return", "typeof", "case"].includes(word))) {
        i++;
        let inClass = false;
        while (i < src.length && (src[i] !== "/" || inClass)) {
          if (src[i] === "\\") i++;
          else if (src[i] === "[") inClass = true;
          else if (src[i] === "]") inClass = false;
          i++;
        }
        i++;
        while (i < src.length && /[a-z]/.test(src[i])) i++;
        last = "/";
        word = "";
        continue;
      }
      if (c === "{") depth++;
      if (c === "}") {
        if (depth === 0 && inExpression) {
          i++;
          return;
        }
        depth--;
      }
      if (/\s/.test(c)) {
        i++;
        continue;
      }
      if (/[\w$]/.test(c)) {
        const s = i;
        while (i < src.length && /[\w$]/.test(src[i])) i++;
        word = src.slice(s, i);
        last = "w";
        continue;
      }
      last = c;
      word = "";
      i++;
    }
  }
  function template() {
    const tpl = { start: i, quasis: [], exprs: [] };
    out.push(tpl);
    i++;
    let s = i;
    while (i < src.length) {
      const c = src[i];
      if (c === "\\") {
        i += 2;
        continue;
      }
      if (c === "`") {
        tpl.quasis.push(src.slice(s, i));
        blank(s, i);
        i++;
        return;
      }
      if (c === "$" && src[i + 1] === "{") {
        tpl.quasis.push(src.slice(s, i));
        blank(s, i);
        i += 2;
        const from = i;
        last = "{";
        word = "";
        code(true);
        const raw = src.slice(from, i - 1);
        tpl.exprs.push({ text: raw.trim(), at: from + raw.indexOf(raw.trim()) });
        s = i;
        continue;
      }
      i++;
    }
  }
  code(false);
  out.masked = masked.join("");
  out.comments = comments;
  return out;
}

// Named functions: `function f(...) {}` and `const f = (...) => ...`.
function functionsOf(file) {
  const { src, code } = file;
  file.blocks = [];
  const out = [];
  for (const m of code.matchAll(/(?:\bfunction\s*([\w$]*)\s*|(?:\b(?:const|let)\s+|,\s*)([\w$]+)\s*=\s*(?:async\s*)?)\(/g)) {
    const open = m.index + m[0].length - 1;
    const close = closing(src, open);
    let k = close + 1;
    while (/\s/.test(src[k])) k++;
    const isArrow = src.startsWith("=>", k);
    if (!m[1] && m[2] === undefined) {
      // anonymous function expression
      if (src[k] === "{") file.blocks.push([k, closing(src, k)]);
      continue;
    }
    if (m[2] !== undefined && !isArrow) continue;
    if (isArrow) {
      k += 2;
      while (/\s/.test(src[k])) k++;
    }
    const params = splitArgs(src.slice(open + 1, close));
    const fn = {
      name: m[1] || m[2],
      file,
      exported: /\bexport\s+(?:async\s+)?$/.test(code.slice(Math.max(0, m.index - 20), m.index)),
      paramsOpen: open,
      defaults: params.map((p) => (p.text.includes("=") ? p.text.slice(p.text.indexOf("=") + 1).trim() : undefined)),
    };
    if (src[k] === "{") {
      fn.body = [k, closing(src, k)];
      file.blocks.push(fn.body);
    } else {
      fn.expression = { pos: k, text: src.slice(k, entryEnd(src, k)).trim() };
    }
    out.push(fn);
  }
  // arrow callbacks with block bodies, so their returns are not their parent's
  for (const m of code.matchAll(/=>\s*\{/g)) {
    const open = m.index + m[0].length - 1;
    file.blocks.push([open, closing(src, open)]);
  }
  return out;
}

// The parts of an expression that can reach the output, with their offsets:
// both arms of a ternary, every operand of || ?? and +, the right of &&.
export function leaves(e, pos) {
  if (e.includes("/")) {
    const chars = e.split("");
    for (const [from, to] of templates(e).comments) for (let k = from; k < to; k++) chars[k] = " ";
    e = chars.join("");
  }
  e = e.replace(/^(\s*)\.\.\./, "$1   ");
  const lead = e.length - e.trimStart().length;
  e = e.trim();
  pos += lead;
  while (e.startsWith("(") && closing(e, 0) === e.length - 1) {
    const inner = e.slice(1, -1);
    const l = inner.length - inner.trimStart().length;
    pos += 1 + l;
    e = inner.trim();
  }
  if (/^(?:async\s*)?(?:\([^()]*\)|[\w$]+)\s*=>/.test(e)) return [];
  const marks = topLevel(e, ["?.", "??", "?", ":"]).filter(([, op]) => op === "?" || op === ":");
  if (marks.length && marks[0][1] === "?") {
    let depth = 0;
    for (const [k, op] of marks) {
      depth += op === "?" ? 1 : -1;
      if (depth === 0) return [...leaves(e.slice(marks[0][0] + 1, k), pos + marks[0][0] + 1), ...leaves(e.slice(k + 1), pos + k + 1)];
    }
  }
  for (const ops of [["||", "??"], [" + ", " +\n"]]) {
    const at = topLevel(e, ops);
    if (!at.length) continue;
    const parts = [];
    let s = 0;
    for (const [k, op] of at) {
      parts.push([e.slice(s, k), pos + s]);
      s = k + op.length;
    }
    parts.push([e.slice(s), pos + s]);
    return parts.flatMap(([p, q]) => leaves(p, q));
  }
  const and = topLevel(e, ["&&"]);
  if (and.length) return leaves(e.slice(and.at(-1)[0] + 2), pos + and.at(-1)[0] + 2);
  return [[e, pos]];
}

function skipString(s, k) {
  const q = s[k];
  k++;
  while (k < s.length && s[k] !== q) {
    if (s[k] === "\\") k++;
    else if (q === "`" && s[k] === "$" && s[k + 1] === "{") k = closing(s, k + 1);
    k++;
  }
  return k;
}

function closing(s, at) {
  let depth = 0;
  for (let k = at; k < s.length; k++) {
    const c = s[k];
    if (c === "'" || c === '"' || c === "`") {
      k = skipString(s, k);
      continue;
    }
    if (c === "/" && s[k + 1] === "/") {
      k = s.indexOf("\n", k);
      continue;
    }
    if ("([{".includes(c)) depth++;
    if (")]}".includes(c) && --depth === 0) return k;
  }
  return -1;
}

function topLevel(e, ops) {
  const hits = [];
  let depth = 0;
  for (let k = 0; k < e.length; k++) {
    const c = e[k];
    if (c === "'" || c === '"' || c === "`") {
      k = skipString(e, k);
      continue;
    }
    if ("([{".includes(c)) depth++;
    else if (")]}".includes(c)) depth--;
    else if (depth === 0) {
      if (e.startsWith("=>", k)) {
        k++;
        continue;
      }
      for (const op of ops) {
        if (e.startsWith(op, k)) {
          hits.push([k, op]);
          k += op.length - 1;
          break;
        }
      }
    }
  }
  return hits;
}

function splitArgs(text) {
  const out = [];
  let s = 0;
  for (const [k] of [...topLevel(text, [","]), [text.length]]) {
    const raw = text.slice(s, k);
    const lead = raw.length - raw.trimStart().length;
    if (raw.trim()) out.push({ text: raw.trim(), offset: s + lead });
    s = k + 1;
  }
  return out;
}

// End of the expression starting at `from`: a `;` at depth 0, or a bracket
// that closes something opened before it.
function statementEnd(s, from) {
  let depth = 0;
  for (let k = from; k < s.length; k++) {
    const c = s[k];
    if (c === "'" || c === '"' || c === "`") {
      k = skipString(s, k);
      continue;
    }
    if (c === "/" && s[k + 1] === "/") {
      k = s.indexOf("\n", k);
      continue;
    }
    if ("([{".includes(c)) depth++;
    else if (")]}".includes(c)) {
      if (depth === 0) return k;
      depth--;
    } else if (depth === 0 && c === ";") return k;
  }
  return s.length;
}

// End of an object literal entry's value: a `,` or closing bracket at depth 0.
function entryEnd(s, from) {
  let depth = 0;
  for (let k = from; k < s.length; k++) {
    const c = s[k];
    if (c === "'" || c === '"' || c === "`") {
      k = skipString(s, k);
      continue;
    }
    // A line comment, skipped as closing() and statementEnd() already do. An
    // apostrophe in one would otherwise open a string that swallows the rest
    // of the entry, and the scan reports garbled hits far from the comment.
    if (c === "/" && s[k + 1] === "/") {
      k = s.indexOf("\n", k);
      continue;
    }
    if ("([{".includes(c)) depth++;
    else if (")]}".includes(c)) {
      if (depth === 0) return k;
      depth--;
    } else if (depth === 0 && (c === "," || c === ";")) return k;
  }
  return s.length;
}

// The collection a callback at `arrowAt` iterates: xs in `xs.map(arrow`.
function receiverOf(s, arrowAt) {
  let k = arrowAt - 1;
  while (/\s/.test(s[k])) k--;
  if (s[k] !== "(") return undefined;
  k--;
  const method = s.slice(0, k + 1).match(/\.\s*(map|flatMap|forEach|filter|some|every|find|reduce|from)\s*$/);
  if (!method) return undefined;
  if (method[1] === "from") return undefined;
  const end = k + 1 - method[0].length;
  let start = end;
  let j = end - 1;
  while (j >= 0) {
    const c = s[j];
    if (")]}".includes(c)) {
      let depth = 0;
      for (; j >= 0; j--) {
        if (")]}".includes(s[j])) depth++;
        if ("([{".includes(s[j]) && --depth === 0) break;
      }
      start = j;
      j--;
      continue;
    }
    if (/[\w$.?]/.test(c)) {
      start = j;
      j--;
      continue;
    }
    if (/\s/.test(c)) {
      let w = j;
      while (w >= 0 && /\s/.test(s[w])) w--;
      if (s[w] === "." || s[start] === ".") {
        j = w;
        continue;
      }
    }
    break;
  }
  const text = s.slice(start, end);
  if (/^(return|await|typeof)\b/.test(text)) return undefined;
  return { text: text.trim(), pos: start + (text.length - text.trimStart().length) };
}

// xs in `for (const x of xs)`.
function loopSource(s, from) {
  const end = statementEnd(s, from);
  const text = s.slice(from, end);
  return { text: text.trim(), pos: from + (text.length - text.trimStart().length) };
}

// a(b).c(d): the last call in a chain, split from what it is called on.
function trailingCall(e) {
  if (!e.endsWith(")")) return undefined;
  let depth = 0;
  for (let k = e.length - 1; k >= 0; k--) {
    const c = e[k];
    if (")]}".includes(c)) depth++;
    if ("([{".includes(c) && --depth === 0) {
      const m = e.slice(0, k).match(/\.\s*([\w$]+)\s*$/);
      if (!m) return undefined;
      return { receiver: e.slice(0, k - m[0].length).trim(), method: m[1], argsText: e.slice(k + 1, -1), argsOffset: k + 1 };
    }
  }
  return undefined;
}
