// A form marked data-back sends the address of the page it was submitted from as `back` (design 4.x, ui-ux-1207): the
// pages send no Referer, so "keep the default" could not otherwise return to the page it was clicked on. Run by
// TestBackScript with `node --test`: the submit handler of web/app.js is cut out and run against a small fake of the DOM.
"use strict";
const test = require("node:test");
const assert = require("node:assert");
const fs = require("node:fs");
const path = require("node:path");

const src = fs.readFileSync(path.join(__dirname, "..", "web", "app.js"), "utf8");
const a = src.indexOf('document.addEventListener("submit", (e) => { // data-back');
const b = src.indexOf("});", a);
assert.ok(a > 0 && b > a, "the data-back handler of app.js was not found");
const section = src.slice(a, b + "});".length);

function submit(dataset, existing) {
  let handler = null;
  const doc = {
    addEventListener: (n, f) => { handler = f; },
    createElement: () => ({}),
  };
  const added = [];
  const form = {
    dataset,
    querySelector: () => existing || null,
    appendChild: (i) => added.push(i),
  };
  const loc = { pathname: "/devices/2", search: "?x=1" };
  new Function("document", "location", section)(doc, loc);
  handler({ target: form });
  return { added, existing };
}

test("a data-back form gets a hidden back field with the page address", () => {
  const { added } = submit({ back: "" });
  assert.strictEqual(added.length, 1);
  assert.strictEqual(added[0].name, "back");
  assert.strictEqual(added[0].type, "hidden");
  assert.strictEqual(added[0].value, "/devices/2?x=1");
});

test("a second submit reuses the field", () => {
  const field = { name: "back", value: "old" };
  const { added } = submit({ back: "" }, field);
  assert.strictEqual(added.length, 0);
  assert.strictEqual(field.value, "/devices/2?x=1");
});

test("a form without data-back is left alone", () => {
  assert.strictEqual(submit({}).added.length, 0);
});
