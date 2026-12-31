// From ui/, build the device frontend, then run: node --test tests/device.browser.mjs
import assert from "node:assert/strict";
import { after, test } from "node:test";
import { resolve } from "node:path";
import { chromium, expect } from "@playwright/test";

const browser = await chromium.launch({
  executablePath: process.env.CHROMIUM_PATH,
  // Local loopback peers must also work on CI without an mDNS responder.
  args: ["--disable-features=WebRtcHideLocalIpsWithMdns"],
});
after(() => browser.close());

test("live peer survives signaling reconnect and reopens consoles on demand", async t => {
  const page = await browser.newPage({ locale: "en-US" });
  t.after(() => page.close());
  const origin = "http://device.test:8080";
  const sockets = [];
  const offerIds = [];
  const errors = [];
  page.on("pageerror", error => errors.push(error.message));
  t.after(() => assert.deepEqual(errors, []));
  await page.route("**/*", route => {
    const { origin: target, pathname } = new URL(route.request().url());
    if (target !== origin) return route.abort();
    if (pathname === "/device/status") return route.fulfill({ json: { isSetup: true } });
    if (pathname === "/device") return route.fulfill({ json: { authMode: "noPassword" } });
    return route.fulfill({
      path: resolve(
        "../static",
        pathname === "/" ? "index.html" : pathname.replace(/^\/(static\/)?/, ""),
      ),
    });
  });
  await page.routeWebSocket("**/*", socket => {
    sockets.push(socket);
    socket.onMessage(data => {
      if (data === "ping") return;
      const message = JSON.parse(data);
      if (message.type === "offer") {
        offerIds.push(message.id);
      }
    });
    socket.send(JSON.stringify({ type: "device-metadata", data: { deviceVersion: "test" } }));
  });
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
