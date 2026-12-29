// The console and the readiness engine are in different languages and different
// modules, and nothing makes them agree. A rule added to the Go table reaches a
// Korean operator as an English code, or as nothing at all, and every other test
// in this suite still passes: the console's own tables are self-consistent, and
// the engine's own tests never look at the console.
//
// So this file reads the Go source and holds the console to it. It is the same
// stance as the contract tests on both sides of the agent protocol, including
// the refusal to skip: a rule table this test cannot find is a rule table nobody
// is checking, which is the situation it exists to prevent.
import assert from "node:assert/strict";
import test from "node:test";
import { readFileSync, existsSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

import { loadApp } from "./app-harness.js";
import { ko } from "../src/i18n.js";

// The engine, found by walking up rather than by a fixed depth, so moving this
// file or the app within the repo does not quietly turn the check off.
function engineSource() {
  const relative = join("apps", "server", "internal", "domain", "dr_readiness.go");
  let dir = dirname(fileURLToPath(import.meta.url));
  for (let up = 0; up < 8; up += 1) {
    const candidate = join(dir, relative);
    if (existsSync(candidate)) return readFileSync(candidate, "utf8");
    dir = dirname(dir);
  }
  assert.fail(`${relative} not found: the console's rule coverage is unverified`);
}

// Every code the engine can put on a finding. Rule codes and the "not checked
// yet" codes are both written `Code: "..."` in the same file and both reach the
// console, so one sweep covers them.
function engineCodes() {
  const codes = [...engineSource().matchAll(/\bCode:\s*"([^"]+)"/g)].map((m) => m[1]);
  // A regex that stops matching is the quiet failure here: it would report a
  // console that knows every one of nothing.
  assert.ok(codes.length >= 40, `only ${codes.length} codes read from the engine; the pattern has drifted`);
  return [...new Set(codes)].sort();
}

test("the console has words for every rule the engine can fire", async () => {
  const { READINESS_REASONS, READINESS_NEXT_STEPS, READINESS_UNCHECKED } = await loadApp([
    "READINESS_REASONS",
    "READINESS_NEXT_STEPS",
    "READINESS_UNCHECKED",
  ]);

  const missing = { reason: [], nextStep: [], korean: [] };
  for (const code of engineCodes()) {
    // "not checked yet" entries are a sentence with no next step, because there
    // is nothing for an operator to do about a check this product has not built.
    const unchecked = code.startsWith("unchecked.");
    const sentence = unchecked ? READINESS_UNCHECKED[code] : READINESS_REASONS[code];
    if (!sentence) {
      missing.reason.push(code);
      continue;
    }
    if (!unchecked && !READINESS_NEXT_STEPS[code]) missing.nextStep.push(code);
    // An English sentence with no Korean reaches half this product's operators
    // in a language they did not choose, which is the failure this pairing of
    // tables exists to prevent.
    if (!ko[sentence] || ko[sentence] === sentence) missing.korean.push(code);
  }

  assert.deepEqual(missing.reason, [], "the engine can fire these and the console cannot name them");
  assert.deepEqual(missing.nextStep, [], "the console names these with no next step an operator can take");
  assert.deepEqual(missing.korean, [], "these reach a Korean operator in English");
});

test("the console invents no rule the engine cannot fire", async () => {
  const { READINESS_REASONS, READINESS_UNCHECKED } = await loadApp([
    "READINESS_REASONS",
    "READINESS_UNCHECKED",
  ]);

  // The other direction matters less than a missing rule, but a code the engine
  // dropped leaves a sentence nobody can ever see, and the next reader cannot
  // tell it from one that is merely rare.
  const known = new Set(engineCodes());
  const stale = [...Object.keys(READINESS_REASONS), ...Object.keys(READINESS_UNCHECKED)]
    .filter((code) => !known.has(code))
    .sort();

  assert.deepEqual(stale, [], "the console carries sentences for rules the engine no longer has");
});
