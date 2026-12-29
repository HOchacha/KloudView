import assert from "node:assert/strict";
import test from "node:test";

import { loadApp } from "./app-harness.js";
import { setLang, translateLive } from "../src/i18n.js";

const { installBlock, installCommands, installDefaults } = await loadApp([
  "installBlock",
  "installCommands",
  "installDefaults",
]);

const toggle = (html, key) => html.match(new RegExp(`<input[^>]*data-install-option="${key}"[^>]*>`))[0];
const both = { ...installDefaults(), terminal: true, autoUpdate: true };

// The shell and self-update let the server run code on a host, so the dialog
// starts with both off and the command it shows asks for neither.
test("the install dialog starts with the remote shell and automatic updates off", () => {
  const html = installBlock("https://kv.example.com", "tok", installDefaults());
  for (const key of ["terminal", "autoUpdate"]) assert.doesNotMatch(toggle(html, key), /checked/);
  for (const key of ["logs", "containers", "vms", "persistentJournal"]) assert.match(toggle(html, key), /checked/);
  assert.match(installCommands("https://kv.example.com", "tok", installDefaults()).pipe, /sh -s -- tok$/);
});

test("over https the dialog asks for them with the opt-in flags", () => {
  const html = installBlock("https://kv.example.com", "tok", both);
  assert.match(toggle(html, "terminal"), /checked/);
  assert.doesNotMatch(toggle(html, "terminal"), /disabled/);
  assert.doesNotMatch(html, /warning-box/);
  assert.match(installCommands("https://kv.example.com", "tok", both).pipe, /sh -s -- tok --terminal --auto-update$/);
});

// The installer refuses both over plain http, so the dialog does not offer a
// command that asks for them, and says why.
test("over plain http the dialog disables both and says https is needed", () => {
  const html = installBlock("http://192.0.2.10:9080", "tok", both);
  for (const key of ["terminal", "autoUpdate"]) {
    assert.match(toggle(html, key), /disabled/);
    assert.doesNotMatch(toggle(html, key), /checked/);
  }
  assert.doesNotMatch(toggle(html, "logs"), /disabled/);
  assert.match(html, /warning-box">Remote shell and automatic updates need https/);
  assert.match(installCommands("http://192.0.2.10:9080", "tok", both).pipe, /sh -s -- tok$/);
});

// As in the installer, http to the host itself crosses no network.
test("a loopback console still offers both", () => {
  for (const origin of ["http://127.0.0.1:9080", "http://localhost:8080", "http://[::1]:8080"]) {
    assert.doesNotMatch(toggle(installBlock(origin, "tok", both), "terminal"), /disabled/, origin);
    assert.match(installCommands(origin, "tok", both).pipe, /--terminal --auto-update$/, origin);
  }
  assert.match(toggle(installBlock("http://127.0.0.1.example.com", "tok", both), "terminal"), /disabled/);
});

test("the https notes read in Korean", () => {
  setLang("ko");
  try {
    for (const english of [
      "Offers approval-gated shell sessions on this host. Off unless chosen, and only over https.",
      "Lets the server replace the agent binary. Off unless chosen, and only over https. Without it, update the host by running the install command again.",
      "Remote shell and automatic updates need https. This console is served over plain http, where anyone on the network path could send a host commands or a binary, so the installer leaves both off.",
    ]) {
      assert.match(translateLive(english), /https/);
      assert.notEqual(translateLive(english), english);
    }
  } finally {
    setLang("en");
  }
});
