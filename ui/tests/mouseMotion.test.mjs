import assert from "node:assert/strict";
import test from "node:test";
import {
  absolutePosition,
  listenForMouseMotion,
  sendRelative,
  wheelSteps,
} from "../src/hooks/mouseMotion.ts";

test("preserve relative travel, side buttons and button-only reports", () => {
  const reports = [];
  for (const [x, y] of [
    [9, 10],
    [271, -144],
    [0, 0],
  ])
    sendRelative(x, y, 0x38, (...r) => reports.push(r));
  assert.deepEqual(reports, [
    [9, 10, 24],
    [127, -127, 24],
    [127, -17, 24],
    [17, 0, 24],
    [0, 0, 24],
  ]);
  assert.equal(wheelSteps(0), 0);
  assert.equal(wheelSteps(-1.25), -1);
  assert.equal(wheelSteps(20000), 127);
  assert.deepEqual(absolutePosition(-20, 900, 960, 540), { x: 0, y: 32767 });
  assert.deepEqual(absolutePosition(480, 270, 960, 540), { x: 16384, y: 16384 });
});

test("raw motion is not double-counted; flush before buttons and discard on unlock", t => {
  t.mock.timers.enable({ apis: ["setTimeout"] });
  t.mock.method(performance, "now", () => 0);
  class Pointer extends Event {
    constructor(type, props) {
      super(type);
      Object.assign(this, { pointerType: "mouse", buttons: 0, movementY: 0 }, props);
    }
  }
  const saved = {
    window: globalThis.window,
    document: globalThis.document,
    PointerEvent: globalThis.PointerEvent,
  };
  globalThis.window = Object.assign(new EventTarget(), { setTimeout });
  globalThis.document = new EventTarget();
  globalThis.PointerEvent = Pointer;
  t.after(() => Object.assign(globalThis, saved));
  const reports = [];
  const frame = Object.assign(new EventTarget(), { onpointerrawupdate: null });
  let locked = true;
  const stop = listenForMouseMotion(frame, {
    relative: true,
    isLocked: () => locked,
    send: (...r) => reports.push(r),
    wheel: () => {},
  });
  const fire = (type, movementX, buttons = 0) =>
    frame.dispatchEvent(new Pointer(type, { movementX, buttons }));
  fire("pointerrawupdate", 5);
  fire("mousemove", 5);
  assert.deepEqual(reports, [[5, 0, 0]]);
  fire("pointerrawupdate", 4);
  fire("pointerrawupdate", 3);
  fire("pointerdown", 0, 1);
  fire("mousedown", 0, 1);
  fire("pointerrawupdate", 8, 1);
  locked = false;
  document.dispatchEvent(new Event("pointerlockchange"));
  t.mock.timers.tick(10);
  assert.deepEqual(reports, [
    [5, 0, 0],
    [7, 0, 0],
    [0, 0, 1],
    [0, 0, 0],
  ]);
  locked = true;
  fire("pointerrawupdate", 0);
  fire("mousemove", 3);
  fire("pointerrawupdate", 5);
  stop();
  t.mock.timers.tick(10);
  assert.deepEqual(reports.slice(4), [[3, 0, 0]]);
});

test("fallback absolute drag releases at the last position, not the origin", t => {
  const saved = { window: globalThis.window, document: globalThis.document };
  globalThis.window = new EventTarget();
  globalThis.document = new EventTarget();
  t.after(() => Object.assign(globalThis, saved));
  const reports = [];
  const frame = Object.assign(new EventTarget(), {
    getBoundingClientRect: () => ({ left: 200, top: 40, width: 960, height: 540 }),
  });
  const stop = listenForMouseMotion(frame, {
    relative: false,
    isLocked: () => false,
    send: (...r) => reports.push(r),
    wheel: () => {},
  });
  frame.dispatchEvent(
    Object.assign(new Event("mousemove"), { clientX: 680, clientY: 310, buttons: 1 }),
  );
  window.dispatchEvent(new Event("blur"));
  window.dispatchEvent(new Event("blur"));
  stop();
  assert.deepEqual(reports, [
    [16384, 16384, 1],
    [16384, 16384, 0],
  ]);
});
