// Loads app.js outside a browser so a test can call the functions that draw
// a page. app.js boots the console when imported and exports nothing, so the
// harness copies the sources to a scratch folder, exports the names asked
// for, and stands in for the browser with objects that accept every call.
import { copyFileSync, mkdtempSync, readdirSync, appendFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";

const inert = new Proxy(function () {}, {
  get: (_, key) => (key === Symbol.toPrimitive ? () => "" : inert),
  apply: () => inert,
  construct: () => inert,
});

export async function loadApp(names) {
  const src = fileURLToPath(new URL("../src/", import.meta.url));
  const dir = mkdtempSync(join(tmpdir(), "kloudview-app-"));
  for (const name of readdirSync(src)) copyFileSync(join(src, name), join(dir, name));
  appendFileSync(join(dir, "app.js"), `\nexport { ${names.join(", ")} };\n`);
  Object.assign(globalThis, {
    window: inert,
    document: inert,
    localStorage: { getItem: () => null, setItem() {} },
    fetch: () => new Promise(() => {}),
    setInterval: () => 0,
  });
  return import(pathToFileURL(join(dir, "app.js")).href);
}
