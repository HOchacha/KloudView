import assert from "node:assert/strict";
import test from "node:test";

import { loadApp } from "./app-harness.js";
import { setLang, translateLive } from "../src/i18n.js";

const { rolloutBanner, state } = await loadApp(["rolloutBanner", "state"]);

// Two different things stop a fleet from taking a target, and an operator
// fixes them in different places: a build stamped with the wrong version is
// republished, while an unsigned one needs the signing key the release
// workflow has not been given.
test("an unsigned build is named as unsigned, not as the wrong version", () => {
  state.liveRollout = {
    target: "v0.4.0",
    withheld: true,
    unsigned: true,
    reason: "the published build is not signed, so nothing is being served",
    total: 43,
    onTarget: 0,
  };
  const banner = rolloutBanner();
  assert.match(banner, /No agent can take v0\.4\.0/);
  assert.match(banner, /is not signed/);
  assert.doesNotMatch(
    banner,
    /the published build is undefined/,
    "the wrong-version wording was used for an unsigned build",
  );
});

test("a build stamped with the wrong version still says so", () => {
  state.liveRollout = { target: "v0.4.0", withheld: true, built: "v0.3.9", total: 43, onTarget: 0 };
  assert.match(rolloutBanner(), /the published build is v0\.3\.9/);
});

test("the unsigned banner reads in Korean", () => {
  state.liveRollout = { target: "v0.4.0", withheld: true, unsigned: true, total: 43, onTarget: 0 };
  const banner = rolloutBanner();
  const sentence = banner.replace(/<[^>]*>/g, "\n").split("\n").filter(Boolean);
  setLang("ko");
  try {
    for (const text of sentence) {
      assert.notEqual(
        translateLive(text),
        text,
        `no Korean for the rollout banner text ${JSON.stringify(text)}`,
      );
    }
  } finally {
    setLang("en");
  }
});
