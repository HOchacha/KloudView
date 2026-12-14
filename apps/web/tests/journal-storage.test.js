import assert from "node:assert/strict";
import test from "node:test";

import { loadApp } from "./app-harness.js";
import { setLang, translateLive } from "../src/i18n.js";

const { journalStorageFact, installCommands } = await loadApp(["journalStorageFact", "installCommands"]);

const text = (html) => html.replace(/<label>.*<\/label>/, "").replace(/<[^>]+>/g, "");

// A node whose journal lives under /run loses the logs that say why it went
// down, so its detail page says so; an agent too old to tell is unknown.
test("the node detail says whether reboot logs survive a reboot", () => {
  assert.equal(text(journalStorageFact({ journalStorage: "persistent" })), "Kept across reboots");
  assert.equal(text(journalStorageFact({ journalStorage: "volatile" })), "Lost at reboot");
  assert.match(journalStorageFact({ journalStorage: "volatile" }), /status-pill warn/);
  assert.equal(text(journalStorageFact({})), "Unknown");
  assert.doesNotMatch(journalStorageFact({}), /warn/);
  assert.equal(text(journalStorageFact({ journalStorage: "<b>x</b>" })), "Unknown");
});

// The installer keeps the journal unless the dialog's toggle is turned off.
test("the install command opts out of the persistent journal only when asked", () => {
  const all = { logs: true, containers: true, vms: true, terminal: true, autoUpdate: true };
  assert.doesNotMatch(installCommands("https://kv", "tok", { ...all, persistentJournal: true }).pipe, /journal/);
  assert.match(
    installCommands("https://kv", "tok", { ...all, persistentJournal: false }).pipe,
    /sh -s -- tok --no-persistent-journal$/,
  );
});

test("the reboot-logs fact reads in Korean", () => {
  setLang("ko");
  try {
    assert.equal(translateLive("Reboot logs"), "재부팅 로그");
    assert.equal(translateLive("Kept across reboots"), "재부팅 후에도 보존");
    assert.equal(translateLive("Lost at reboot"), "재부팅 시 사라짐");
    assert.equal(translateLive("Unknown"), "알 수 없음");
    const hint = "Keeps the journal across reboots, capped at 1G. A Storage= or SystemMaxUse= the host already sets is left alone.";
    assert.notEqual(translateLive(hint), hint);
  } finally {
    setLang("en");
  }
});
