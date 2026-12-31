// Run from ui/: node tests/cas.browser.mjs (requires Playwright Chromium, no KVM).
import assert from "node:assert/strict";
import { after, test } from "node:test";
import { fileURLToPath } from "node:url";
import { chromium } from "@playwright/test";
import { build } from "vite";

const [{ output }] = await build({
  configFile: false,
  logLevel: "error",
  resolve: { alias: { "@": fileURLToPath(new URL("../src", import.meta.url)) } },
  esbuild: { jsx: "automatic" },
  define: { "process.env.NODE_ENV": '"production"' },
  build: {
    lib: { entry: "tests/cas.fixture.jsx", name: "fixture", formats: ["iife"] },
    write: false,
  },
});
const browser = await chromium.launch({
  executablePath: process.env.CHROMIUM_PATH,
  args: [
    "--enable-unsafe-webgpu",
    "--enable-unsafe-swiftshader",
    "--use-angle=swiftshader",
    "--enable-features=Vulkan",
    "--use-vulkan=swiftshader",
    "--disable-vulkan-surface",
  ],
});
after(() => browser.close());

// Inspect the composited image: WebGL's drawing buffer can already be discarded.
async function checkColors(page, scale, brightness, renderScale = scale) {
  const png = await page.locator("canvas").screenshot();
  const colors = await page.evaluate(async base64 => {
    const image = new Image();
    image.src = "data:image/png;base64," + base64;
    await image.decode();
    const canvas = document.createElement("canvas");
    canvas.width = image.width;
    canvas.height = image.height;
    const ctx = canvas.getContext("2d");
    ctx.drawImage(image, 0, 0);
    return [20, image.height - 20].flatMap(y =>
      [...ctx.getImageData(20, y, 1, 1).data].slice(0, 3),
    );
  }, png.toString("base64"));
  const expected = [239, 128, 49, 64, 64, 191];
  assert.ok(
    colors.every((c, i) => Math.abs(c - expected[i] * brightness) < 5),
    String(colors),
  );
  const size = await page
    .locator("canvas")
    .evaluate(c => [c.width, c.height, c.clientWidth, c.clientHeight]);
  assert.deepEqual(size, [160 * renderScale, 90 * renderScale, 160 * scale, 90 * scale]);
}

for (const backend of ["WebGL", "WebGPU"]) {
  test(backend + " renders and repaints a paused frame", async t => {
    const page = await browser.newPage();
    t.after(() => page.close());
    page.setDefaultTimeout(5000);
    await page.route("**/*", route =>
      route.fulfill({ contentType: "text/html", body: '<!doctype html><div id="root"></div>' }),
    );
    await page.goto("https://localhost/");
    await page.addStyleTag({ content: "canvas { width: 100%; height: 100%; }" });
    await page.addScriptTag({ content: output[0].code });
    await page.evaluate(async backend => {
      if (backend === "WebGL") Object.defineProperty(navigator, "gpu", { value: undefined });
      await window.fixture.mount();
    }, backend);
    await page.waitForSelector("body[data-ready] canvas:visible");
    assert.equal(await page.evaluate(() => window.statusAtReady.backend), backend);
    await checkColors(page, 1, 1);
    await page.evaluate(() => window.update(2, 0.75));
    await checkColors(page, 2, 0.75, 1);
  });
}
