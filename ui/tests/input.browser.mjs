// From ui/: node tests/input.browser.mjs. No KVM or signaling server needed.
import assert from "node:assert/strict";
import { after, test } from "node:test";
import { chromium } from "@playwright/test";
import { build } from "vite";
import { resolve } from "node:path";

const [{ output }] = await build({
  configFile: false,
  logLevel: "error",
  resolve: { alias: { "@": resolve("src"), "@hooks": resolve("src/hooks") } },
  esbuild: { jsx: "automatic" },
  define: { "process.env.NODE_ENV": '"production"' },
  build: {
    lib: { entry: "tests/input.fixture.jsx", name: "fixture", formats: ["iife"] },
    write: false,
  },
});
const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_PATH });
after(() => browser.close());

for (const version of [1, 2]) {
  test("HID v" + version + ": one reply owner, reliable buttons and compatible wheel", async t => {
    const page = await browser.newPage();
    t.after(() => page.close());
    await page.route("**/*", route =>
      route.fulfill({
        contentType: "text/html",
        body: '<!DOCTYPE html><body style="margin:0"><div id="root"></div></body>',
      }),
    );
    await page.goto("https://localhost/");
    await page.addScriptTag({ content: output[0].code });
    const result = await page.evaluate(v => window.fixture.exercise(v), version);
    assert.equal(result.updates, 3);
    assert.equal(result.staleUpdates, 0);
    assert.equal(result.paste, false);
    assert.equal(result.version, version);
    assert.deepEqual(result.reliable[0], [1, 2]);
    const pointers = result.reliable.filter(b => b[0] === 3);
    assert.deepEqual(
      pointers.map(b => b.at(-1)),
      [0, 8, 0, 0],
    );
    assert.deepEqual(pointers[0].slice(1, 9), [0, 0, 64, 0, 0, 0, 64, 0]);
    assert.deepEqual(pointers[1].slice(1, 9), pointers[2].slice(1, 9));
    assert.deepEqual(
      result.motion.map(b => b[0]),
      [3],
    );
    const wheel = result.reliable.filter(b => b[0] === 4);
    if (version === 2) {
      assert.deepEqual(wheel, [
        [4, 2, 1],
        [4, 254, 255],
        [4, 254, 255],
      ]);
      assert.equal(result.legacy.length, 0);
    } else {
      assert.deepEqual(wheel, []);
      assert.deepEqual(
        result.legacy.map(r => [r.method, r.params.wheelY]),
        [
          ["wheelReport", 2],
          ["wheelReport", -2],
          ["wheelReport", -2],
        ],
      );
    }
  });
}

test("React RPC hooks, stores and Promise calls share the same channel listener", async t => {
  const page = await browser.newPage();
  t.after(() => page.close());
  await page.route("**/*", route =>
    route.fulfill({ contentType: "text/html", body: '<div id="root"></div>' }),
  );
  await page.goto("https://localhost/");
  await page.addScriptTag({ content: output[0].code });
  const result = await page.evaluate(() => window.fixture.exerciseRpc());
  assert.equal(result.listeners, 1);
  assert.deepEqual(result.events, ["videoInputState", "videoInputState", "usbState", "usbState"]);
  assert.deepEqual(result.replies, [true, -32001]);
  assert.deepEqual(result.update, { phase: "checking" });
  assert.deepEqual(result.macros, ["first", "second"]);
  assert.equal(result.disconnected, -32001);
  assert.equal(result.ready, false);
  assert.equal(result.replayed, 0);
});
