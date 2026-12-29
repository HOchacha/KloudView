// Every button in this console is gated by one line in policy.js, and the
// gating is fail-open: app.js reads `actionPermissions[action]` and disables the
// button only `if (permission && !can(...))`. An action the map does not mention
// is therefore offered to everyone, who then gets a refusal from the server.
//
// policy.test.js checks three actions by name, which is a spot check and not a
// lever: `generate-dr-sheet` and `confirm-dr-sheet` reached the branch ungated
// with that test passing. So this derives the list instead of restating it --
// any action whose own handler sends a write is one the server will refuse, and
// a button the server will refuse is a button this console should not offer.
import assert from "node:assert/strict";
import test from "node:test";
import { readFileSync } from "node:fs";

import { actionPermissions } from "../src/policy.js";

const source = readFileSync(new URL("../src/app.js", import.meta.url), "utf8");

// The dispatcher is a chain of `a === "name"` branches. Taking the text from
// each branch to the next is enough to see what that branch does; a handler
// that writes through a shared helper is missed, which makes this test
// conservative rather than wrong.
function handlers() {
  const marks = [...source.matchAll(/\ba === "([a-z0-9-]+)"/g)];
  assert.ok(marks.length > 40, `only ${marks.length} action branches found; the pattern has drifted`);
  return marks.map((mark, at) => ({
    action: mark[1],
    body: source.slice(mark.index, marks[at + 1]?.index ?? source.length),
  }));
}

// Actions that send a write and are deliberately not gated, because what they
// write belongs to whoever is pressing the button.
const SELF_SCOPED = [
  "logout",
  "edit-profile",
  "notifications",
  // POSTs to /api/v1/access/evaluate, which answers what a subject could do and
  // changes nothing. A read that has to be a POST to carry its question.
  "test-access",
];

// Gaps this feature found and did not cause. Each posts to an incident route
// and should carry an incidents grant, so a reader is offered a button the
// server then refuses. Not a way past the server, which still decides, and the
// operator role carries incidents:* anyway -- which is why nobody noticed.
// Reported rather than fixed: they are outside the DR readiness change, and
// this list is here so it shrinks and never grows.
const KNOWN_UNGATED_IN_BASE = [
  "declare-from-alerts", // POST /api/v1/incidents -- incidents:create
  "attach-resource", // POST /api/v1/incidents/{id}/events -- incidents:update
  "detach-resource", // as above
  "attach-log-lines", // as above
];

test("every action whose handler writes is gated by a permission", () => {
  const writes = /method:\s*"(POST|PUT|PATCH|DELETE)"/;
  const allowed = new Set([...SELF_SCOPED, ...KNOWN_UNGATED_IN_BASE]);
  const ungated = [
    ...new Set(
      handlers()
        .filter(
          (h) => writes.test(h.body) && !actionPermissions[h.action] && !allowed.has(h.action),
        )
        .map((h) => h.action),
    ),
  ].sort();

  assert.deepEqual(
    ungated,
    [],
    "these actions send a write and no permission gates their button, so every reader is offered them",
  );
});

// An allow-list that outlives what it allows stops being a record and starts
// being a place to hide things.
test("nothing in the ungated list has quietly been gated or removed", () => {
  const known = new Set(handlers().map((h) => h.action));
  for (const action of [...SELF_SCOPED, ...KNOWN_UNGATED_IN_BASE]) {
    assert.ok(known.has(action), `${action} is listed here and no longer exists; drop the entry`);
  }
  for (const action of KNOWN_UNGATED_IN_BASE) {
    assert.ok(
      !actionPermissions[action],
      `${action} is gated now; take it out of the known-gaps list`,
    );
  }
});

test("the DR sheet actions are gated by the grants the server enforces", () => {
  // Named rather than derived, because these three are the ones whose grants
  // are new in this feature and the routes that check them are new too.
  assert.deepEqual(actionPermissions["generate-dr-sheet"], ["dr-sheets", "create"]);
  assert.deepEqual(actionPermissions["confirm-dr-sheet"], ["dr-sheets", "confirm"]);
  // The CSV holds the day already on screen, so it is gated by what the page
  // itself is read with rather than by a grant of its own.
  assert.deepEqual(actionPermissions["export-dr-sheet"], ["protection-groups", "read"]);
});
