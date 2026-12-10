// A dialog that a POST rendered at a path with no page (/devices/add, /folders/new) sends the address bar back to its home
// page when it closes (design 4.x, devices-add-url), run by TestDialogHomeScript with `node --test`: the close handler of
// web/app.js is cut out and run against a small fake of the DOM.
"use strict";
const test = require("node:test");
const assert = require("node:assert");
const fs = require("node:fs");
const path = require("node:path");

const src = fs.readFileSync(path.join(__dirname, "..", "web", "app.js"), "utf8");
const a = src.indexOf('document.addEventListener("close", (e) => { // a dialog the URL opened');
const b = src.indexOf("}, true);", a);
assert.ok(a > 0 && b > a, "the close handler of app.js was not found");
const section = src.slice(a, b + "}, true);".length);

function close(dataset, href) {
  let handler = null, replaced = null;
  const doc = { addEventListener: (n, f) => { handler = f; } };
  const loc = { href, pathname: new URL(href).pathname };
  const hist = { replaceState: (s, t, u) => { replaced = String(u); } };
  new Function("document", "location", "history", "returnFocus", "URL", section)(doc, loc, hist, () => {}, URL);
  handler({ target: { dataset } });
  return replaced;
}

test("the enrollment dialog of a POST at /devices/add replaces the address with the overview", () => {
  assert.strictEqual(close({ home: "/" }, "https://x/devices/add"), "/");
});

test("a dialog with no data-home leaves the address alone", () => {
  assert.strictEqual(close({}, "https://x/devices/add"), null);
});

test("data-clear still removes its parameters", () => {
  assert.strictEqual(close({ clear: "file" }, "https://x/folders/1?file=a&dir=d"), "https://x/folders/1?dir=d");
});
