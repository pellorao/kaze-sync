// Behaviour test of the copy buttons in web/app.js, run by TestCopyButtonScript with `node --test`: the copy handler is
// cut out of app.js and run against a small fake of the DOM and of the clock.
"use strict";
const test = require("node:test");
const assert = require("node:assert");
const fs = require("node:fs");
const path = require("node:path");

const src = fs.readFileSync(path.join(__dirname, "..", "web", "app.js"), "utf8");
const a = src.indexOf('document.addEventListener("click", async (e) => {\n    const b = e.target.closest("[data-copy]");');
const b = src.indexOf("  // A countdown that reaches zero");
assert.ok(a > 0 && b > a, "the copy handler of app.js was not found");

test("a second click within 1.5 s keeps the original label", async () => {
  let handler;
  const timers = [];
  const label = { textContent: "Copy" };
  const btn = { dataset: { copy: "code" }, lastChild: label };
  const document = {
    addEventListener(t, f) { handler = f; },
    getElementById: () => ({ textContent: "x" }),
  };
  const run = new Function("document", "navigator", "rt", "setTimeout", "clearTimeout",
    src.slice(a, b));
  run(document, { clipboard: { writeText: async () => {} } }, () => "Copied",
    (f) => { timers.push(f); return timers.length; }, (id) => { if (id) timers[id - 1] = null; });
  const ev = { target: { closest: () => btn } };
  await handler(ev);
  await handler(ev);
  for (const f of timers) if (f) f();
  assert.strictEqual(label.textContent, "Copy");
});
