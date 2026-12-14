import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";

const source = readFileSync(new URL("../src/app.js", import.meta.url), "utf8");

// Text a person typed reaches the page through a template literal, so the
// escape is the only thing between a name and the markup it can become. The
// sanitiser in setHTML drops handlers and script tags, which stops the name
// executing but not the elements it introduces.
const TYPED_FIELDS =
  "(name|hostname|username|displayName|title|description|reason|summary|label)";

test("text a person typed is escaped where it is interpolated", () => {
  const pattern = new RegExp(
    "\\$\\{((?:[A-Za-z_$][\\w$]*)\\??\\." + TYPED_FIELDS + ")\\}",
    "g",
  );
  const unescaped = [];
  source.split("\n").forEach((line, index) => {
    for (const match of line.matchAll(pattern)) {
      const root = match[1].split(".")[0];
      if (["state", "location", "window", "document", "console"].includes(root)) continue;
      unescaped.push(`line ${index + 1}: \${${match[1]}}`);
    }
  });
  assert.deepEqual(unescaped, [], "interpolate these through escapeHTML");
});

test("free text inside an attribute is escaped, or it closes the attribute", () => {
  const pattern = /(?:value|title|placeholder|alt|aria-label|data-target-name)="\$\{([^{}]+)\}"/g;
  // What a person typed, not what the code wrote. A label the source picks
  // from a fixed pair is not free text.
  const freeText = /\b(query|name|hostname|username|displayName|description|reason|summary)\b/i;
  const unescaped = [];
  source.split("\n").forEach((line, index) => {
    for (const match of line.matchAll(pattern)) {
      if (match[1].includes("escapeHTML")) continue;
      if (!freeText.test(match[1])) continue;
      unescaped.push(`line ${index + 1}: ${match[0].slice(0, 60)}`);
    }
  });
  assert.deepEqual(unescaped, [], "interpolate these through escapeHTML");
});

// Agent, alert and silence ids come from the API like any other field, and the
// sortable rows that carry them escape them.
test("agent, alert and silence ids are escaped where the rows carry them", () => {
  const raw = [
    ...source.matchAll(/data-(?:agent-id|alert-id|live-agent|silence-id)="\$\{(?!escapeHTML\()[^}]*\}"/g),
    ...source.matchAll(/>\$\{a\.(?:resourceId|status)\}</g),
  ].map((m) => m[0]);
  assert.deepEqual(raw, []);
});

test("what an agent reports about itself is escaped in the agents table", () => {
  // An agent sends its version, capabilities, OS label and id, so a host
  // that is compromised writes these strings.
  const reported = /\$\{(?![^{}]*escapeHTML)([^{}]*\b(?:version|capabilities|os)\b[^{}]*)\}|data-(?:live-agent|agent-id|agent-pick)="\$\{(?!escapeHTML)([^{}]+)\}"/g;
  const unescaped = [];
  source.split("\n").forEach((line, index) => {
    if (!line.includes("data-live-agent")) return;
    for (const match of line.matchAll(reported)) unescaped.push(`line ${index + 1}: ${match[0]}`);
  });
  assert.deepEqual(unescaped, [], "interpolate these through escapeHTML");
});

// A watch state comes from the server's inventory reading. One the console has
// no label for is shown as sent, so it goes through the escape too.
test("a watch state without a label is escaped", () => {
  const fallback = source.match(/WATCH_STATES\[w\.state\] \|\| ([^\]]+)\]/);
  assert.ok(fallback, "the watches tab labels its states from WATCH_STATES");
  assert.equal(fallback[1], "escapeHTML(w.state)");
});

// Ids and scope paths come from the API like any other field.
test("rule and silence ids and scope paths are escaped where interpolated", () => {
  const raw = [
    ...source.matchAll(/data-(?:rule|silence)-id="\$\{(?!escapeHTML\()[^}]*\}"/g),
    ...source.matchAll(/>\$\{[a-z]\.scopePath[^}]*\}</g),
  ].map((m) => m[0]);
  assert.deepEqual(raw, []);
});

// The rule form's name suggestion follows what the rule watches.
test("the rule name example fits the rule kind and reads in Korean", async () => {
  const examples = source.match(/const RULE_NAME_EXAMPLE = (\{[^}]*\})/);
  assert.ok(examples, "the rule form names an example per kind");
  const byKind = Function(`return ${examples[1]}`)();
  assert.deepEqual(Object.keys(byKind).sort(), ["metric", "service", "vm-state"]);
  assert.equal(new Set(Object.values(byKind)).size, 3, "each kind has its own example");
  assert.doesNotMatch(source, /id="rule-name"[^>]*placeholder="[A-Z]/, "the placeholder comes from the table");
  const { ko } = await import("../src/i18n.js");
  for (const example of Object.values(byKind)) assert.ok(ko[example], `no Korean for ${example}`);
});

// A rule's Condition cell reads differently per kind (a metric, a service, a
// process, a port, a mount, a VM's state), so the column sorts by that text
// rather than by one kind's field.
test("the alert rules' Condition column sorts by what each cell shows", () => {
  const rules = source.slice(source.indexOf("function alertRulesPage()"));
  const column = rules.match(/\{ key: "condition", label: "Condition", value: ([^\n]*) \},/);
  assert.ok(column, "the alert rules table names a Condition column");
  assert.match(column[1], /ruleCondition\(r\)/);
});
