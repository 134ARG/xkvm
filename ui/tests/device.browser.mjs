// From ui/, build both frontends, then run: node --test tests/device.browser.mjs
import assert from "node:assert/strict";
import { after, test } from "node:test";
import { readFile } from "node:fs/promises";
import { resolve } from "node:path";
import { chromium, expect } from "@playwright/test";

const browser = await chromium.launch({
  executablePath: process.env.CHROMIUM_PATH,
  // Local loopback peers must also work on CI without an mDNS responder.
  args: ["--disable-features=WebRtcHideLocalIpsWithMdns"],
});
after(() => browser.close());

async function fixture(
  t,
  { desktop = false, profiles = [], setup = true, passwordless = false } = {},
) {
  const page = await browser.newPage({ locale: "en-US" });
  t.after(() => page.close());
  const root = resolve(desktop ? "dist" : "../static");
  const origin = desktop ? "https://desktop.test" : "http://device.test:8080";
  const requests = [];
  const sockets = [];
  const offers = [];
  const offerIds = [];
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
        status: signedIn || passwordless ? 200 : 401,
        json: { authMode: passwordless ? "noPassword" : "password" },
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
      if (data === "ping") return;
      const message = JSON.parse(data);
      if (message.type === "offer") {
        offers.push(socket.url());
        offerIds.push(message.id);
      }
    });
    socket.send(JSON.stringify({ type: "device-metadata", data: { deviceVersion: "test" } }));
  });
  return { page, origin, requests, sockets, offers, offerIds };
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

test("passwordless hardware settings keep meters, host receiver and display independent", async t => {
  const { page, origin } = await fixture(t, { passwordless: true });
  const cfg = JSON.parse(await readFile("../kvm_config.example.json", "utf8"));
  cfg.host_metrics.enabled = true;
  await page.addInitScript(config => {
    window.writes = {};
    const create = RTCPeerConnection.prototype.createDataChannel;
    RTCPeerConnection.prototype.createDataChannel = function (label, options) {
      if (label !== "rpc") return create.call(this, label, options);
      const rpc = new EventTarget();
      rpc.readyState = "open";
      const { edid, ...tuning } = config.video;
      const results = {
        getGPIOChips: [{ path: "gpiochip2", info: "test" }],
        getGPIOChipLines: 4,
        getGPIOConfig: config.gpio,
        getSensorChips: [],
        getSensorConfig: config.sensors,
        getVFDConfig: config.vfd,
        getHostMetricsConfig: config.host_metrics,
        getPWMChips: [],
        getVUConfig: config.vu,
        getUsbConfig: config.usb.identity,
        getUsbDevices: config.usb.devices,
        getDeviceID: "test",
        getKeyboardMacros: [],
        getEDID: edid,
        getVideoState: { tuning, playout: {}, ready: false },
      };
      rpc.send = raw => {
        const { method, id, params } = JSON.parse(raw);
        if (method.startsWith("set")) window.writes[method] = params;
        else if (!(method in results)) return;
        const data = JSON.stringify({ jsonrpc: "2.0", id, result: results[method] });
        queueMicrotask(() => rpc.dispatchEvent(new MessageEvent("message", { data })));
      };
      setTimeout(() => rpc.onopen(), 10);
      return rpc;
    };
  }, cfg);

  await page.goto(origin + "/settings/hardware");
  const sources = page.locator('select:has(option[value="net_tx"])');
  await expect(sources.nth(1)).toHaveValue("ram");
  await sources.first().selectOption("gpu_temp");
  await page.locator('select:has(option[value="mika"])').selectOption("mika");
  await page.locator('select:has(option[value="tcp"])').selectOption("tcp");
  await page.locator('select:has(option[value="gpiochip2"])').first().selectOption("gpiochip2");
  const writes = await page.evaluate(() => window.writes);
  assert.deepEqual(
    writes.setVUConfig.vuConfig.meters.map(m => m.source),
    ["gpu_temp", "ram"],
  );
  assert.deepEqual(writes.setVFDConfig.vfdConfig, { ...cfg.vfd, theme: "mika" });
  assert.deepEqual(writes.setHostMetricsConfig.settings, { ...cfg.host_metrics, transport: "tcp" });
  assert.deepEqual(writes.setGPIOConfig.gpioConfig.power, {
    chip: "gpiochip2",
    line: -1,
    active_high: true,
  });

  await page.goto(origin + "/settings/video");
  const slider = page.locator("#video-bitrate");
  await expect(slider).toHaveValue("5000");
  await slider.press("ArrowRight");
  await page.getByRole("button", { name: "Apply", exact: true }).click();
  assert.equal(await page.evaluate(() => window.writes.setVideoTuning.settings.bitrate_kbps), 5100);
});

test("signaling errors end loading and retries ignore the previous offer", async t => {
  const { page, origin, sockets, offerIds } = await fixture(t, { passwordless: true });
  await page.goto(origin);
  await expect.poll(() => offerIds.length).toBe(1);
  const error = id => sockets[0].send(JSON.stringify({ id, error: "offer rejected" }));
  const retry = page.getByRole("button", { name: "Try again" });
  error(offerIds[0]);
  await retry.click();
  await expect.poll(() => offerIds.length).toBe(2);
  assert.notEqual(offerIds[0], offerIds[1]);
  error(offerIds[0]);
  await expect(retry).toHaveCount(0);
  error(offerIds[1]);
  await expect(retry).toBeVisible();
});

test("console channels are lazy and follow the current peer", async t => {
  const { page, origin, sockets, offerIds } = await fixture(t, { passwordless: true });
  page.setDefaultTimeout(5000);
  await page.addInitScript(() => {
    const create = RTCPeerConnection.prototype.createDataChannel;
    window.consoleEvents = [];
    RTCPeerConnection.prototype.createDataChannel = function (label, options) {
      if (label === "rpc") window.sender = this;
      return create.call(this, label, options);
    };
  });
  const events = () => page.evaluate(() => window.consoleEvents);
  const connect = async index => {
    await expect.poll(() => offerIds.length).toBe(index + 1);
    // Complete ICE locally using a second real peer instead of an XKVM board.
    await page.waitForFunction(() => window.sender.iceGatheringState === "complete");
    await page.evaluate(async index => {
      const receiver = (window.receiver = new RTCPeerConnection());
      const stream = document.createElement("canvas").captureStream(1);
      receiver.addTrack(stream.getVideoTracks()[0], stream);
      receiver.ondatachannel = ({ channel }) => {
        if (channel.label === "rpc") {
          window.rpc = channel;
          channel.onmessage = ({ data }) => {
            const { method, id } = JSON.parse(data);
            const results = {
              getSerialPorts: [{ path: "/dev/ttyS1", type: "serial", info: "UART" }],
              getSerialPortPath: "/dev/ttyS1",
              getSerialSettings: {
                baudRate: "115200",
                dataBits: "8",
                parity: "none",
                stopBits: "1",
              },
            };
            if (method in results) {
              channel.send(JSON.stringify({ jsonrpc: "2.0", id, result: results[method] }));
            }
          };
        }
        if (!["terminal", "serial"].includes(channel.label)) return;
        const name = channel.label + index;
        window.consoleEvents.push("open " + name);
        channel.onclose = () => window.consoleEvents.push("close " + name);
      };
      await receiver.setRemoteDescription(window.sender.localDescription);
      await receiver.setLocalDescription(await receiver.createAnswer());
    }, index);
    await page.waitForFunction(() => window.receiver.iceGatheringState === "complete");
    const data = await page.evaluate(() => btoa(JSON.stringify(window.receiver.localDescription)));
    sockets[index].send(JSON.stringify({ type: "answer", id: offerIds[index], data }));
    await page.waitForFunction(() => window.rpc?.readyState === "open");
  };
  await page.goto(origin);
  await connect(0);
  assert.deepEqual(await events(), []);
  const open = page.getByRole("button", { name: "Web Terminal" });
  await open.click();
  await expect.poll(events).toEqual(["open terminal0"]);
  await page.getByRole("button", { name: "Close", exact: true }).click();
  await expect.poll(events).toEqual(["open terminal0", "close terminal0"]);
  // A signaling reconnect alone should leave the working peer intact.
  await sockets[0].close();
  await expect.poll(() => sockets.length).toBe(2);
  await page.evaluate(() => window.rpc.close());
  await expect(page.getByRole("button", { name: "Try again" })).toBeVisible();
  assert.equal(offerIds.length, 1);
  await page.getByRole("button", { name: "Try again" }).click();
  await connect(1);
  await open.click();
  const beforeSerial = ["open terminal0", "close terminal0", "open terminal1"];
  await expect.poll(events).toEqual(beforeSerial);
  await page.getByRole("button", { name: "Close", exact: true }).click();
  await page.getByRole("button", { name: "Serial Console", exact: true }).click();
  await expect(page.getByRole("button", { name: "ATX Power Control" })).toBeVisible();
  await expect(page.locator('select:has(option[value="/dev/ttyS1"])')).toHaveValue("/dev/ttyS1");
  await expect.poll(events).toEqual([...beforeSerial, "close terminal1"]);
  await page.getByRole("button", { name: "Open Console" }).click();
  await expect.poll(events).toEqual([...beforeSerial, "close terminal1", "open serial1"]);
  await expect(page.getByRole("button", { name: "Open Console" })).toHaveCount(0);
});
