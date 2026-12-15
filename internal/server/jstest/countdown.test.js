// Behaviour test of countdowns() in web/app.js (run by TestCountdownScript): when a countdown reaches zero the whole
// sentence around it ("{time} left") becomes "Expired", not "Expired left".
"use strict";
const test = require("node:test");
const assert = require("node:assert");
const fs = require("node:fs");
const path = require("node:path");

const src = fs.readFileSync(path.join(__dirname, "..", "web", "app.js"), "utf8");
const a = src.indexOf("let expiryRefresh = 0;");
const b = src.indexOf("countdowns(document);", a);
assert.ok(a > 0 && b > a, "countdowns was not found in app.js");

test("a countdown that reaches zero replaces the whole sentence with Expired", () => {
  const intervals = [], timers = [];
  let now = 1000000;
  const sentence = { textContent: "x" };
  const span = { dataset: { countdown: "1010" }, textContent: "", isConnected: true, parentElement: sentence, closest: () => ({}) };
  const rt = (k) => (k === "js.expired" ? "Expired" : k);
  const fn = new Function("$$", "rt", "Date", "setInterval", "clearInterval", "setTimeout", "refresh",
    src.slice(a, b) + "\nreturn countdowns;");
  const countdowns = fn(() => [span], rt, { now: () => now }, (f) => { intervals.push(f); return 1; }, () => {}, (f, ms) => timers.push(ms), () => {});
  countdowns({});
  assert.strictEqual(span.textContent, "0:10");
  now += 10000;
  intervals[0]();
  assert.strictEqual(sentence.textContent, "Expired");
  assert.deepStrictEqual(timers, [1500]);
});

test("a countdown whose node left the document stops its timer", () => {
  const intervals = [], cleared = [];
  const span = { dataset: { countdown: "2000" }, textContent: "", isConnected: true, parentElement: {}, closest: () => null };
  const fn = new Function("$$", "rt", "Date", "setInterval", "clearInterval", "setTimeout", "refresh",
    src.slice(a, b) + "\nreturn countdowns;");
  const countdowns = fn(() => [span], (k) => k, { now: () => 1000000 }, (f) => { intervals.push(f); return 7; }, (t) => cleared.push(t), () => {}, () => {});
  countdowns({});
  span.isConnected = false;
  intervals[0]();
  assert.deepStrictEqual(cleared, [7]);
});
