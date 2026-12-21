// From ui/: npm run i18n:compile && node tests/events.browser.mjs
import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { after, test } from "node:test";
import { chromium } from "@playwright/test";
import { build } from "vite";
import tailwindcss from "@tailwindcss/vite";
import { resolve } from "node:path";

const [{ output }] = await build({
  configFile: false,
  plugins: [
    tailwindcss(),
    {
      // useAppNavigation imports the mode flags from the app entry point.
      name: "fixture-device-mode",
      load(id) {
        if (id === resolve("src/main.tsx"))
          return "export const isOnDevice = true, isNative = false";
      },
    },
  ],
  logLevel: "error",
  resolve: {
    alias: {
      "@": resolve("src"),
      "@hooks": resolve("src/hooks"),
      "@components": resolve("src/components"),
      "@localizations": resolve("localization/paraglide"),
    },
  },
  esbuild: { jsx: "automatic" },
  define: { "process.env.NODE_ENV": '"production"' },
  build: {
    lib: { entry: "tests/events.fixture.jsx", name: "fixture", formats: ["iife"] },
    write: false,
  },
});
const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_PATH });
after(() => browser.close());
async function mount(t, view) {
  const page = await browser.newPage();
  t.after(() => page.close());
  page.setDefaultTimeout(5000);
  await page.route("**/*", route =>
    route.fulfill({ contentType: "text/html", body: '<!DOCTYPE html><div id="root"></div>' }),
  );
  await page.goto("https://localhost/");
  await page.addStyleTag({ content: output.find(o => o.fileName.endsWith(".css")).source });
  await page.addScriptTag({ content: output[0].code });
  await page.evaluate(view => window.fixture.mount(view, "en"), view);
  return page;
}

test("settings only request metadata and apply both limits", async t => {
  const page = await mount(t, "settings");
  const days = page.locator("#retention-days");
  await days.fill("0");
  await page.locator("button[type=submit]").click();
  assert.equal(await page.evaluate(() => window.calls.length), 1);
  assert.equal(await page.evaluate(() => window.calls[0].params.query.statusOnly), true);
  await days.fill("7");
  await page.locator("#retention-size").fill("8");
  await page.locator("input[type=checkbox]").uncheck();
  await page.locator("button[type=submit]").click();
  await page.waitForFunction(() => window.calls.length === 2);
  assert.deepEqual(await page.evaluate(() => window.calls[1]), {
    method: "setHostEventConfig",
    params: { settings: { enabled: false, maxDays: 7, maxMiB: 8 } },
  });
  assert.equal(await page.locator("details").count(), 0);
});

test("timeline filters, snapshots, older pages and incremental updates", async t => {
  const page = await mount(t, "history");
  await page.getByRole("button", { name: "Host event log" }).click();
  await page.locator("details").first().waitFor();
  assert.equal(await page.locator("details").count(), 6);
  await page.locator("summary").first().click();
  await page.getByText("At the time of this event").first().waitFor();
  await page.getByRole("button", { name: "Warnings only" }).click();
  assert.equal(await page.locator("details").count(), 1);
  await page.getByRole("button", { name: "Warnings only" }).click();
  await page.getByRole("button", { name: "USB", exact: true }).click();
  assert.equal(await page.locator("details").count(), 2);
  await page.getByRole("button", { name: "All", exact: true }).click();
  await page.evaluate(() => {
    window.keys = [];
    document.addEventListener("keydown", e => window.keys.push(e.key));
  });
  await page.getByRole("searchbox").pressSequentially("Fedora");
  assert.deepEqual(await page.evaluate(() => window.keys), []);
  assert.equal(await page.locator("details").count(), 1);
  const download = page.waitForEvent("download");
  await page.getByRole("button", { name: "Export visible events" }).click();
  const row = JSON.parse(await readFile(await (await download).path(), "utf8"));
  assert.equal(row.value, "Fedora-Workstation.iso");
  await page.getByRole("searchbox").fill("");
  await page.getByRole("button", { name: "Load earlier events" }).click();
  await page.waitForFunction(() => document.querySelectorAll("details").length === 9);
  await page.evaluate(() =>
    window.entries.unshift({
      ...window.entries[0],
      kind: "power.off",
      id: 10,
      value: "",
      durationMs: 0,
    }),
  );
  await page.waitForFunction(() => document.querySelectorAll("details").length === 10);
  assert.match(await page.locator("summary").first().innerText(), /Power LED turned off/);
  assert.equal(await page.locator("input[type=number]").count(), 0);
  assert.equal(await page.evaluate(() => window.calls.at(-1).params.query.after), 9);
  await page.getByRole("button", { name: "Close" }).click();
  await page.locator("details").first().waitFor({ state: "detached" });
  const calls = await page.evaluate(() => window.calls.length);
  await page.waitForTimeout(2700);
  assert.equal(await page.evaluate(() => window.calls.length), calls);
});

test("status controls match toolbar buttons and open anchored panels without resizing video", async t => {
  const page = await mount(t, "history");
  const events = page.getByRole("button", { name: "Host event log" });
  const metrics = page.getByRole("button", { name: "Metrics" });
  const power = page.getByRole("button", { name: "ATX Power Control" });
  await metrics.getByText("24.5°C").waitFor();
  assert.equal(await page.evaluate(() => window.calls.length), 0);
  const style = button =>
    button.locator(":scope > div").evaluate(el => {
      const { height, borderRadius, border, backgroundColor, boxShadow, padding } =
        getComputedStyle(el);
      return { height, borderRadius, border, backgroundColor, boxShadow, padding };
    });
  for (const dark of [false, true]) {
    await page.evaluate(dark => document.documentElement.classList.toggle("dark", dark), dark);
    await page.waitForTimeout(250);
    const standard = await style(page.getByRole("button", { name: "Settings" }));
    assert.equal(standard.height, "28px");
    for (const button of [metrics, power, events]) assert.deepEqual(await style(button), standard);
  }

  const video = page.locator("#video");
  const before = await video.boundingBox();
  const transition = locator => locator.evaluate(el => getComputedStyle(el).transitionDuration);
  await page.getByRole("button", { name: "Paste text" }).click();
  await page.locator("textarea").waitFor();
  await page.getByRole("button", { name: "Virtual Media" }).click();
  await page.getByRole("heading", { name: "Virtual Media" }).waitFor();
  await page.getByRole("button", { name: "Extension", exact: true }).click();
  const extension = page.locator("[data-anchor]").filter({ hasText: "Extensions" });
  await extension.waitFor();
  const extensionDuration = await transition(extension);
  assert.notEqual(extensionDuration, "0s");
  await metrics.click();
  await page.getByText("RAM", { exact: true }).waitFor();
  await power.click();
  await page.getByText("HDD", { exact: true }).waitFor();
  // A panel that immediately closes can still be visible during its exit transition.
  await page.getByText("RAM", { exact: true }).waitFor({ state: "detached" });
  assert.equal(await power.getAttribute("aria-expanded"), "true");
  assert.equal(
    await power.getAttribute("aria-controls"),
    await page.evaluate(() => document.activeElement.id),
  );
  // Compare the SVGs themselves: PWR is on and HDD is idle in the fixture.
  const color = icon => icon.evaluate(el => getComputedStyle(el).color);
  for (const [index, label] of ["PWR", "HDD"].entries()) {
    const inside = page.getByText(label, { exact: true }).locator("svg");
    assert.equal(await color(power.locator("svg").nth(index)), await color(inside), label);
  }
  await events.click();
  const search = page.getByRole("searchbox");
  await search.waitFor();
  assert.deepEqual(await video.boundingBox(), before);
  const panel = page.locator("[data-anchor]").filter({ has: search });
  assert.equal(await transition(panel), extensionDuration);
  const box = await panel.boundingBox();
  const trigger = await events.boundingBox();
  assert.ok(box.y >= trigger.y + trigger.height && box.x <= trigger.x);
  await search.pressSequentially("Fed");
  await page.keyboard.press("Escape");
  await search.waitFor({ state: "detached" });
  await page.waitForFunction(() => document.activeElement.id === "videoFocusTrap");
  await page.setViewportSize({ width: 360, height: 600 });
  await page.emulateMedia({ reducedMotion: "reduce" });
  await events.click();
  await search.waitFor();
  const narrow = await panel.boundingBox();
  assert.ok(narrow.x >= 0 && narrow.x + narrow.width <= 360);
  assert.equal(await panel.evaluate(el => getComputedStyle(el).transitionProperty), "none");
  const top = (await search.boundingBox()).y;
  await page.getByRole("button", { name: "Load earlier events" }).scrollIntoViewIfNeeded();
  assert.equal((await search.boundingBox()).y, top);
  await page.keyboard.press("Escape");
  await search.waitFor({ state: "detached" });
  await events.click();
  await search.waitFor();
  await page.mouse.click(3, 200);
  await search.waitFor({ state: "detached" });
});

test("rapid Settings clicks do not leave a blocking backdrop or a paused video trap", async t => {
  const page = await mount(t, "history");
  const settings = page.getByRole("button", { name: "Settings", exact: true });
  const box = await settings.boundingBox();
  const x = box.x + box.width / 2;
  const y = box.y + box.height / 2;
  const dialog = page.getByRole("dialog");
  const back = dialog.getByRole("link", { name: "Back to KVM" });
  const videoFocused = () =>
    page.waitForFunction(() => document.activeElement.id === "videoFocusTrap");
  await videoFocused();
  // Raw clicks at the same point: locator.click() would wait out a stale overlay.
  for (let i = 0; i < 3; i++) {
    await page.mouse.click(x, y);
    await back.waitFor();
    await page.waitForFunction(() => document.activeElement.closest('[role="dialog"]') !== null);
    await page.mouse.click(x, y);
    await videoFocused();
    assert.ok(
      await settings.evaluate((el, { x, y }) => el.contains(document.elementFromPoint(x, y)), {
        x,
        y,
      }),
    );
  }
  // A fast close used to leave a 500 ms timer that paused the trap again.
  await page.waitForTimeout(550);
  await page.mouse.down();
  assert.equal(await page.evaluate(() => document.activeElement.id), "videoFocusTrap");
  await page.mouse.up();
  await back.waitFor();
  await page.keyboard.press("Escape");
  await dialog.waitFor({ state: "detached" });
  await videoFocused();
});
