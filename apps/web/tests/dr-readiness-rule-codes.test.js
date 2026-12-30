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

// Files found by walking up rather than by a fixed depth, so moving this file
// or the app within the repo does not quietly turn the checks off.
function repoFile(...parts) {
  const relative = join(...parts);
  let dir = dirname(fileURLToPath(import.meta.url));
  for (let up = 0; up < 8; up += 1) {
    const candidate = join(dir, relative);
    if (existsSync(candidate)) return candidate;
    dir = dirname(dir);
  }
  assert.fail(`${relative} not found: this check cannot run and must not pass`);
}

// Every file of the engine that defines rules. A rule family kept beside the
// code that fires it is a file this sweep has to be told about, and a new one
// left out here is a family nobody is checking -- so the count below is held
// to a floor per file as well as over the whole.
const ENGINE_FILES = ["dr_readiness.go", "failover_readiness.go"];

const engineSource = () =>
  ENGINE_FILES.map((name) =>
    readFileSync(repoFile("apps", "server", "internal", "domain", name), "utf8"),
  ).join("\n");

const contractFile = () => repoFile("docs", "contracts", "agent-server.json");

// Every code the engine can put on a finding. Rule codes and the "not checked
// yet" codes are both written `Code: "..."` in the same file and both reach the
// console, so one sweep covers them.
function engineCodes() {
  const codes = [...engineSource().matchAll(/\bCode:\s*"([^"]+)"/g)].map((m) => m[1]);
  // A regex that stops matching is the quiet failure here: it would report a
  // console that knows every one of nothing.
  assert.ok(codes.length >= 60, `only ${codes.length} codes read from the engine; the pattern has drifted`);
  // Each file has to contribute, or a family moved out of one of them stopped
  // being swept and every assertion below still passed.
  for (const name of ENGINE_FILES) {
    const own = readFileSync(repoFile("apps", "server", "internal", "domain", name), "utf8");
    assert.ok(
      [...own.matchAll(/\bCode:\s*"([^"]+)"/g)].length > 0,
      `${name} defines no rule codes; either it no longer holds rules or the pattern has drifted`,
    );
  }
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

// Code coverage is not sentence coverage. The console writes its own prose for
// each rule, deliberately -- it says "your backup tool" where the engine says
// "a backup tool" -- so the two sentences cannot be compared outright. But where
// a sentence lists the literal words this product accepts, the list itself is
// not prose and has to be complete, or an operator is told a word is unusable
// when it is. That drift happened once already: `canceled` was added to the
// contract's failure list and to the engine's next step, and the console's copy
// of the same list kept nine of the ten words.
test("the console's next step names every copy result word the contract accepts", async () => {
  const { READINESS_NEXT_STEPS } = await loadApp(["READINESS_NEXT_STEPS"]);
  const contract = JSON.parse(
    readFileSync(contractFile(), "utf8"),
  ).protectionCopyResults;
  assert.ok(contract, "protectionCopyResults is not in the contract");

  const sentence = READINESS_NEXT_STEPS["copy.result-unrecognised"];
  assert.ok(sentence, "the console has no next step for copy.result-unrecognised");

  const missing = [...contract.succeeded, ...contract.failed]
    .filter((word) => word !== "" && !new RegExp(`\\b${word}\\b`).test(sentence))
    .sort();
  assert.deepEqual(
    missing,
    [],
    "the contract accepts these words and the console does not tell the operator so",
  );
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
