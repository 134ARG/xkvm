// From ui/, build both frontends, then run: node --test tests/device.browser.mjs
import assert from "node:assert/strict";
import { after, test } from "node:test";
import { resolve } from "node:path";
import { chromium, expect } from "@playwright/test";

const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_PATH });
after(() => browser.close());

async function fixture(t, { desktop = false, profiles = [], setup = true } = {}) {
  const page = await browser.newPage({ locale: "en-US" });
  t.after(() => page.close());
  const root = resolve(desktop ? "dist" : "../static");
  const origin = desktop ? "https://desktop.test" : "http://device.test:8080";
  const requests = [];
  const sockets = [];
  const offers = [];
  const errors = [];
  page.on("pageerror", error => errors.push(error.message));
  t.after(() => assert.deepEqual(errors, []));

  if (desktop) {
    await page.addInitScript(connections => {
      window.__TAURI_INTERNALS__ = {
        async invoke(command) {
          if (command === "get_config") {
            await new Promise(resolve => setTimeout(resolve, 30));
            return { connections, settings: {} };
          }
          if (command === "update_last_connected") return;
          throw new Error("Unexpected command " + command);
        },
      };
    }, profiles);
  }

  let signedIn = false;
  await page.route("**/*", route => {
    const req = route.request();
    const url = new URL(req.url());
    if (req.resourceType() === "document")
      return route.fulfill({ path: resolve(root, "index.html") });
    if (req.resourceType() !== "fetch") {
      if (url.origin !== origin) return route.abort();
      return route.fulfill({ path: resolve(root, url.pathname.replace(/^\/(static\/)?/, "")) });
    }
    const headers = {
      "Access-Control-Allow-Origin": origin,
      "Access-Control-Allow-Credentials": "true",
    };
    requests.push(req.method() + " " + url.href);
    if (url.pathname.endsWith("/device/status"))
      return route.fulfill({ headers, json: { isSetup: setup } });
    if (url.pathname.endsWith("/device")) {
      return route.fulfill({
        headers,
        status: signedIn ? 200 : 401,
        json: { authMode: "password" },
      });
    }
    if (url.pathname.endsWith("/device/setup")) setup = signedIn = true;
    else if (url.pathname.endsWith("/auth/login-local")) signedIn = true;
    else if (url.pathname.endsWith("/auth/logout")) signedIn = false;
    else errors.push("Unexpected request " + url.href);
    return route.fulfill({ headers, json: {} });
  });
  await page.routeWebSocket("**/*", socket => {
    sockets.push(socket);
    socket.onMessage(data => {
      if (data !== "ping" && JSON.parse(data).type === "offer") offers.push(socket.url());
    });
    socket.send(JSON.stringify({ type: "device-metadata", data: { deviceVersion: "test" } }));
  });
  return { page, origin, requests, sockets, offers };
}

test("browser first run, session negotiation and reconnect stay on the page origin", async t => {
  const { page, origin, requests, sockets, offers } = await fixture(t, { setup: false });
  await page.goto(origin);
  await page.locator('a[href="/welcome/mode"]').click();
  await page.locator('input[value="password"]').check();
  await page.locator('button[type="submit"]').click();
  await page.locator('input[name="password"]').fill("test-only");
  await page.locator('input[name="confirmPassword"]').fill("test-only");
  await page.locator('button[type="submit"]').click();
  const signaling = "ws://device.test:8080/webrtc/signaling/client";
  await expect.poll(() => offers).toEqual([signaling]);
  await sockets[0].close();
  await expect.poll(() => offers).toEqual([signaling, signaling]);
  assert.ok(requests.includes("POST " + origin + "/device/setup"));
  assert.ok(requests.every(request => request.split(" ")[1].startsWith(origin + "/")));
});

test("desktop without a device goes to profile setup without contacting the WebView origin", async t => {
  const { page, origin, requests } = await fixture(t, { desktop: true });
  await page.goto(origin);
  await expect(page).toHaveURL(origin + "/setup");
  assert.deepEqual(requests, []);
});

test("desktop login, signaling and logout use the selected profile, including its path", async t => {
  const base = "https://kvm.test:8443/proxy";
  const profiles = [{ id: "one", name: "First", url: base + "/", is_default: true }];
  const { page, origin, requests, offers } = await fixture(t, { desktop: true, profiles });
  await page.goto(origin);
  await page.locator('input[name="password"]').fill("test-only");
  await page.locator('button[type="submit"]').click();
  await expect.poll(() => offers).toEqual(["wss://kvm.test:8443/proxy/webrtc/signaling/client"]);
  await page.getByRole("button", { name: "Log out" }).click();
  await expect(page).toHaveURL(origin + "/login-local");
  assert.ok(requests.includes("POST " + base + "/auth/login-local"));
  assert.ok(requests.includes("POST " + base + "/auth/logout"));
  assert.ok(requests.every(request => request.split(" ")[1].startsWith(base + "/")));
});

test("switching desktop profiles moves both HTTP and signaling to the chosen device", async t => {
  const profiles = [
    { id: "one", name: "First", url: "https://first.test", is_default: true },
    { id: "two", name: "Second", url: "https://second.test" },
  ];
  const { page, origin, requests, offers } = await fixture(t, { desktop: true, profiles });
  await page.goto(origin);
  await page.locator('input[name="password"]').fill("test-only");
  await page.locator('button[type="submit"]').click();
  await expect.poll(() => offers.at(-1)).toBe("wss://first.test/webrtc/signaling/client");
  await page.goto(origin + "/settings/connections");
  await page.getByRole("button", { name: "Connect", exact: true }).click();
  await expect.poll(() => offers.at(-1)).toBe("wss://second.test/webrtc/signaling/client");
  assert.ok(requests.includes("GET https://second.test/device/status"));
  assert.ok(requests.includes("GET https://second.test/device"));
});
