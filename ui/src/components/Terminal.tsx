import { useEffect } from "react";
import "react-simple-keyboard/build/css/index.css";
import { XMarkIcon } from "@heroicons/react/16/solid";
import { useXTerm } from "react-xtermjs";
import { FitAddon } from "@xterm/addon-fit";
import { WebLinksAddon } from "@xterm/addon-web-links";
import { WebglAddon } from "@xterm/addon-webgl";
import { Unicode11Addon } from "@xterm/addon-unicode11";
import { ClipboardAddon } from "@xterm/addon-clipboard";

import { AvailableTerminalTypes, useUiStore } from "@hooks/stores";
import { Button } from "@components/Button";
import { m } from "@localizations/messages.js";

const isWebGl2Supported = !!document.createElement("canvas").getContext("webgl2");

// Terminal theme configuration
const SOLARIZED_THEME = {
  background: "#0f172a", // Solarized base03
  foreground: "#839496", // Solarized base0
  cursor: "#93a1a1", // Solarized base1
  cursorAccent: "#002b36", // Solarized base03
  black: "#073642", // Solarized base02
  red: "#dc322f", // Solarized red
  green: "#859900", // Solarized green
  yellow: "#b58900", // Solarized yellow
  blue: "#268bd2", // Solarized blue
  magenta: "#d33682", // Solarized magenta
  cyan: "#2aa198", // Solarized cyan
  white: "#eee8d5", // Solarized base2
  brightBlack: "#002b36", // Solarized base03
  brightRed: "#cb4b16", // Solarized orange
  brightGreen: "#586e75", // Solarized base01
  brightYellow: "#657b83", // Solarized base00
  brightBlue: "#839496", // Solarized base0
  brightMagenta: "#6c71c4", // Solarized violet
  brightCyan: "#93a1a1", // Solarized base1
  brightWhite: "#fdf6e3", // Solarized base3
} as const;

const TERMINAL_CONFIG = {
  theme: SOLARIZED_THEME,
  fontFamily: "'Fira Code', Menlo, Monaco, 'Courier New', monospace",
  fontSize: 13,
  allowProposedApi: true,
  scrollback: 1000,
  cursorBlink: true,
  smoothScrollDuration: 100,
  macOptionIsMeta: true,
  macOptionClickForcesSelection: true,
  convertEol: true,
  linuxMode: false,
  // Add these configurations:
  cursorStyle: "block",
  rendererType: "canvas", // Ensure we're using the canvas renderer
  unicode: { activeVersion: "11" },
} as const;

function Terminal({
  title,
  peer,
  type,
}: {
  readonly title: string;
  readonly peer: RTCPeerConnection;
  readonly type: Exclude<AvailableTerminalTypes, "none">;
}) {
  const { setTerminalType, setDisableVideoFocusTrap } = useUiStore();
  const { instance, ref } = useXTerm({ options: TERMINAL_CONFIG });

  useEffect(() => {
    if (!instance || peer.signalingState === "closed") return;
    const dataChannel = peer.createDataChannel(type === "kvm" ? "terminal" : "serial");
    dataChannel.binaryType = "arraybuffer";
    dataChannel.onmessage = e => instance.write(new Uint8Array(e.data));
    dataChannel.onclose = () => setTerminalType("none");
    setDisableVideoFocusTrap(true);
    const onDataHandler = instance.onData(data => {
      if (dataChannel.readyState === "open") dataChannel.send(data);
    });

    // Setup escape key handler
    const onKeyHandler = instance.onKey(e => {
      const { domEvent } = e;
      if (domEvent.key === "Escape") {
        setTerminalType("none");
        setDisableVideoFocusTrap(false);
        domEvent.preventDefault();
      }
    });

    // The serial console carries raw bytes, not terminal resize messages.
    const sendSize = () => {
      if (type === "kvm" && dataChannel.readyState === "open") {
        dataChannel.send(JSON.stringify({ rows: instance.rows, cols: instance.cols }));
      }
    };
    dataChannel.onopen = sendSize;
    const onResizeHandler = instance.onResize(sendSize);
    return () => {
      dataChannel.onclose = dataChannel.onmessage = dataChannel.onopen = null;
      dataChannel.close();
      onDataHandler.dispose();
      onKeyHandler.dispose();
      onResizeHandler.dispose();
      setDisableVideoFocusTrap(false);
    };
  }, [peer, type, instance, setDisableVideoFocusTrap, setTerminalType]);

  useEffect(() => {
    if (!instance) return;

    // Load the fit addon
    const fitAddon = new FitAddon();
    instance.loadAddon(fitAddon);

    instance.loadAddon(new ClipboardAddon());
    instance.loadAddon(new Unicode11Addon());
    instance.loadAddon(new WebLinksAddon());

    if (isWebGl2Supported) {
      const webGl2Addon = new WebglAddon();
      webGl2Addon.onContextLoss(() => webGl2Addon.dispose());
      instance.loadAddon(webGl2Addon);
    }

    const fit = () => {
      try {
        fitAddon.fit();
      } catch {
        // Container not laid out / zero-sized yet; a later fit will correct it.
      }
    };

    // Initial fit after layout, and again once the web font finishes loading.
    // xterm derives cell size from the font; fitting before the font loads
    // yields the wrong row count (the bottom margin until the first resize).
    const raf = requestAnimationFrame(fit);
    document.fonts?.ready.then(fit);

    // Re-fit on any container size change (Tauri window resize, panel show).
    // ResizeObserver is more reliable here than the window 'resize' event.
    const resizeObserver = new ResizeObserver(() => fit());
    if (ref.current) resizeObserver.observe(ref.current);

    return () => {
      cancelAnimationFrame(raf);
      resizeObserver.disconnect();
    };
  }, [instance, ref]);

  return (
    <div onKeyDown={e => e.stopPropagation()} onKeyUp={e => e.stopPropagation()}>
      <div className="fixed bottom-0 w-full">
        <div className="h-[500px] w-full bg-[#0f172a]">
          <div className="flex items-center justify-center border-y border-y-slate-800/30 bg-white px-2 py-1 dark:border-y-slate-300/20 dark:bg-slate-800">
            <h2 className="self-center font-sans text-[12px] text-slate-700 select-none dark:text-slate-300">
              {title}
            </h2>
            <div className="absolute right-2">
              <Button
                size="XS"
                theme="light"
                text={m.close()}
                LeadingIcon={XMarkIcon}
                onClick={() => setTerminalType("none")}
              />
            </div>
          </div>

          <div className="h-[calc(100%-36px)] p-3">
            <div ref={ref} style={{ height: "100%", width: "100%" }} />
          </div>
        </div>
      </div>
    </div>
  );
}

export default Terminal;
