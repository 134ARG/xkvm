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

for (const scenario of [
  "WebGL",
  "WebGPU",
  "configure",
  "validation",
  "submit",
  "runtime",
  "lost",
]) {
  test("CAS: " + scenario, async t => {
    const page = await browser.newPage();
    t.after(() => page.close());
    page.setDefaultTimeout(5000);
    await page.route("**/*", route =>
      route.fulfill({ contentType: "text/html", body: '<!doctype html><div id="root"></div>' }),
    );
    await page.goto("https://localhost/");
    await page.addStyleTag({ content: "canvas {width: 100%; height: 100%;}" });
    await page.addScriptTag({ content: output[0].code });
    await page.evaluate(async mode => {
      if (mode === "WebGL") Object.defineProperty(navigator, "gpu", { value: undefined });
      const get = HTMLCanvasElement.prototype.getContext;
      window.contexts = [];
      HTMLCanvasElement.prototype.getContext = function (type, ...args) {
        const context = get.call(this, type, ...args);
        if (type !== "2d" && context) window.contexts.push(type);
        return context;
      };
      if (mode === "configure") {
        GPUCanvasContext.prototype.configure = () => {
          throw new Error("configure");
        };
      }
      if (mode === "validation" || mode === "runtime") {
        const bind = GPUDevice.prototype.createBindGroup;
        GPUDevice.prototype.createBindGroup = function (desc) {
          if (mode === "runtime" && !document.body.dataset.ready) return bind.call(this, desc);
          return bind.call(this, { ...desc, entries: [] });
        };
      }
      await window.fixture.mount();
    }, scenario);
    await page.waitForSelector("body[data-ready] canvas:visible");
    const first = scenario === "WebGL" ? ["webgl"] : ["webgpu"];
    if (["configure", "validation"].includes(scenario)) first.push("webgl");
    assert.deepEqual(await page.evaluate(() => window.contexts), first);
    await checkColors(page, 1, 1);

    if (["WebGL", "WebGPU"].includes(scenario)) {
      await page.evaluate(() => {
        WebGLRenderingContext.prototype.texImage2D = () => {
          throw new Error("Unnecessary video upload on repaint");
        };
        window.update(1, 0.75);
      });
      await checkColors(page, 1, 0.75);
      // A CSS-only resize must not change the backing size, even on a
      // paused frame. Zoom in and out without changing the source.
      for (const scale of [2, 0.5]) {
        await page.evaluate(scale => window.update(scale, 0.75), scale);
        await checkColors(page, scale, 0.75, 1);
      }
    }
    await page.evaluate(mode => {
      if (mode === "submit")
        GPUQueue.prototype.submit = () => {
          throw new Error("submit");
        };
      if (mode === "lost")
        document.querySelector("canvas").getContext("webgpu").getConfiguration().device.destroy();
      window.update(2, 0.5, true);
    }, scenario);
    if (["submit", "runtime", "lost"].includes(scenario)) {
      await page.waitForFunction(() => window.contexts.includes("webgl"));
    }
    await page.waitForSelector('body[data-ready] canvas[width="320"]:visible');
    await checkColors(page, 2, 0.5);
    await page.evaluate(() => window.update(2, 1));
    await checkColors(page, 2, 1, 1);
    const status = await page.evaluate(() => window.statusAtReady);
    assert.equal(status.backend, scenario === "WebGPU" ? "WebGPU" : "WebGL");
    const reason = {
      WebGL: "unavailable",
      configure: "init",
      validation: "init",
      submit: "runtime",
      runtime: "runtime",
      lost: "runtime",
    };
    assert.equal(status.fallback, reason[scenario]);
    if (["WebGL", "WebGPU"].includes(scenario))
      assert.deepEqual(await page.evaluate(() => window.contexts), first);
  });
}
