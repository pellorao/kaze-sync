// Behaviour test of refresh() in web/app.js (run by TestRefreshSeqScript): a response that is not from the newest
// request must not overwrite the page.
"use strict";
const test = require("node:test");
const assert = require("node:assert");
const fs = require("node:fs");
const path = require("node:path");

const src = fs.readFileSync(path.join(__dirname, "..", "web", "app.js"), "utf8");
const a = src.indexOf("function retryLater()");
const b = src.indexOf("// The hint \"content updated\"", a);
assert.ok(a > 0 && b > a, "refresh was not found in app.js");
// refreshSeq is declared above refresh() (next to heldSeq); the test declares it too when the source has it.
const decl = /let heldSeq = 0, refreshSeq = 0;/.test(src) ? "let refreshSeq = 0, heldSeq = 0;" : "";
const body = src.slice(a, b);

// Fakes: one live region; fetch answers are released by hand.
function setup() {
  const pending = [], timers = [];
  const drawn = [];
  const region = { dataset: { live: "x" }, replaceChildren: (...n) => drawn.push(n[0]) };
  const fetch = () => new Promise((res) => pending.push(res));
  const make = (text) => ({ ok: true, redirected: false, url: "http://h/", text: async () => text });
  const DOMParser = function () { this.parseFromString = (t) => ({ t }); };
  const $ = (sel, root) => (root && root.t !== undefined ? { dataset: {}, childNodes: [root.t] } : null);
  const $$ = (sel) => (sel === "[data-live]" ? [region] : []);
  const fn = new Function("fetch", "DOMParser", "$", "$$", "document", "location", "main", "notif", "liveURL", "dropStaleTip", "renderTimes", "countdowns", "bulkState", "focusSlot", "pushReload", "refreshHeld", "setTimeout", "flush",
    "let dirty = false; const busy = () => false;\n" + decl + "\n" + body + "\nreturn refresh;");
  const refresh = fn(fetch, DOMParser, $, $$, { importNode: (n) => n }, { href: "http://h/" }, null, null, "/", () => {}, () => {}, () => {}, () => {}, () => null, null, () => {}, (f, ms) => timers.push(ms), () => {});
  return { refresh, pending, drawn, make, timers };
}

test("an older refresh response arriving last does not overwrite the newer one", async () => {
  const { refresh, pending, drawn, make } = setup();
  const first = refresh(), second = refresh();
  pending[1](make("new")); await second;
  pending[0](make("old")); await first;
  assert.deepStrictEqual(drawn, ["new"]);
});

test("a single refresh still draws", async () => {
  const { refresh, pending, drawn, make } = setup();
  const p = refresh();
  pending[0](make("only")); await p;
  assert.deepStrictEqual(drawn, ["only"]);
});

test("a failed newest refresh asks again later, a few times only", async () => {
  const { refresh, pending, drawn, make, timers } = setup();
  const first = refresh(), second = refresh();
  pending[0](make("old")); await first; // dropped: a newer request is out
  pending[1]({ ok: false, redirected: false, url: "http://h/", text: async () => "" }); await second; // 503
  assert.deepStrictEqual(drawn, []);
  assert.deepStrictEqual(timers, [5000], "no retry was scheduled");
  for (let i = 0; i < 4; i++) { const p = refresh(); pending[pending.length - 1](Promise.reject(new Error("net"))); await p.catch(() => {}); }
  assert.ok(timers.length <= 3, "retries are not bounded: " + timers);
});
