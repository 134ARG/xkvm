export function sendRelative(
  x: number,
  y: number,
  buttons: number,
  send: (x: number, y: number, buttons: number) => void,
) {
  if (!Number.isFinite(x) || !Number.isFinite(y)) return;
  let dx = Math.trunc(x),
    dy = Math.trunc(y);
  // Signed HID axes are -127..127. Keep the entire movement, including
  // coalesced events, and still send zero-motion button transitions.
  do {
    const sx = Math.max(-127, Math.min(127, dx));
    const sy = Math.max(-127, Math.min(127, dy));
    send(sx, sy, buttons & 31);
    dx -= sx;
    dy -= sy;
  } while (dx || dy);
}

export function wheelSteps(delta: number) {
  return Math.sign(delta) * Math.min(127, Math.max(1, Math.trunc(Math.abs(delta) / 100)));
}

export function absolutePosition(x: number, y: number, width: number, height: number) {
  const toHid = (position: number, size: number) =>
    Math.round(Math.min(1, Math.max(0, position / size)) * 32767);
  return { x: toHid(x, width), y: toHid(y, height) };
}

interface MouseOptions {
  relative: boolean;
  isLocked: () => boolean;
  send: (x: number, y: number, buttons: number) => void;
  wheel: (event: WheelEvent) => void;
}

// Like JetKVM #1969, send the first motion immediately. While a raw mouse
// is busy, keep the latest absolute position or sum all relative deltas.
export function listenForMouseMotion(
  frame: HTMLElement,
  { relative, isLocked, send, wheel }: MouseOptions,
) {
  const controller = new AbortController();
  const { signal } = controller;
  const raw = "onpointerrawupdate" in frame;
  let rawActive = false;
  let rawPosition: PointerEvent | undefined;
  let last = -Infinity;
  let buttons = 0;
  let lastX = 0,
    lastY = 0;
  let pending: { x: number; y: number } | undefined;
  let timer = 0;

  function clear() {
    clearTimeout(timer);
    timer = 0;
    pending = undefined;
  }
  function flush() {
    if (!pending) return;
    const { x, y } = pending;
    clear();
    if (relative && !isLocked()) return;
    last = performance.now();
    lastX = x;
    lastY = y;
    send(x, y, buttons);
  }
  function release() {
    clear();
    last = -Infinity;
    rawActive = false;
    rawPosition = undefined;
    if (buttons) send(relative ? 0 : lastX, relative ? 0 : lastY, 0);
    buttons = 0;
  }
  function move(e: MouseEvent, buttonEvent = false) {
    if (relative && !isLocked()) return;
    const next = e.buttons & 31;
    const changed = buttons !== next;
    if (buttonEvent && !changed) return;
    if (changed && relative) flush();
    buttons = next;
    if (relative) {
      const dx = buttonEvent ? 0 : e.movementX,
        dy = buttonEvent ? 0 : e.movementY;
      if (!changed && !dx && !dy) return;
      pending = { x: (pending?.x ?? 0) + dx, y: (pending?.y ?? 0) + dy };
    } else {
      // The frame already excludes letterboxing and is shared with CAS.
      const rect = frame.getBoundingClientRect();
      if (!rect.width || !rect.height) return;
      pending = absolutePosition(
        e.clientX - rect.left,
        e.clientY - rect.top,
        rect.width,
        rect.height,
      );
    }
    const delay = last + 5 - performance.now();
    if (!raw || changed || delay <= 0) flush();
    else if (!timer) timer = window.setTimeout(flush, Math.ceil(delay));
  }

  if (raw) {
    frame.addEventListener(
      "pointerrawupdate",
      e => {
        if (!(e instanceof PointerEvent) || e.pointerType !== "mouse") return;
        // Some browsers advertise raw events but give zero deltas under lock.
        if (relative && (!isLocked() || (!e.movementX && !e.movementY))) return;
        rawActive = true;
        if (!relative) rawPosition = e;
        move(e);
      },
      { signal },
    );
    frame.addEventListener(
      "pointermove",
      e => {
        if (!rawActive || relative || e.pointerType !== "mouse") return;
        // An ordinary move often repeats the last raw sample. Use it only
        // when it supplies a position/button transition the raw stream missed.
        const prev = rawPosition;
        rawPosition = undefined;
        if (
          prev &&
          prev.clientX === e.clientX &&
          prev.clientY === e.clientY &&
          prev.buttons === e.buttons
        )
          return;
        move(e);
      },
      { signal },
    );
  }
  frame.addEventListener(
    "mousemove",
    e => {
      if (!rawActive) move(e);
    },
    { signal },
  );
  const button = (e: MouseEvent) => {
    if (e.button >= 3 && e.button <= 4) e.preventDefault();
    move(e, true);
  };
  // Pointer events cover touch and pen. Mouse down/up also report changes
  // of an additional button when another is already held.
  frame.addEventListener(
    "pointerdown",
    e => {
      if (!relative && e.isTrusted && frame.hasPointerCapture?.(e.pointerId) === false)
        frame.setPointerCapture?.(e.pointerId);
      button(e);
    },
    { signal },
  );
  frame.addEventListener("pointerup", button, { signal });
  frame.addEventListener("mousedown", button, { signal });
  frame.addEventListener("mouseup", button, { signal });
  frame.addEventListener(
    "auxclick",
    e => {
      if (e.button === 3 || e.button === 4) e.preventDefault();
    },
    { signal },
  );
  frame.addEventListener("pointercancel", release, { signal });
  frame.addEventListener(
    "wheel",
    e => {
      flush();
      wheel(e);
    },
    { signal, passive: true },
  );
  frame.addEventListener("contextmenu", e => e.preventDefault(), { signal });
  window.addEventListener("blur", release, { signal });
  document.addEventListener("visibilitychange", release, { signal });
  document.addEventListener("pointerlockchange", release, { signal });
  return () => {
    controller.abort();
    release();
  };
}
