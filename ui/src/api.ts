import { useNativeConfig } from "@/stores/nativeConfigStore";

export const isNative = import.meta.env.MODE === "tauri";

export interface Device {
  authMode: "password" | "noPassword";
}

// Browser requests use the page origin. Desktop profiles may include a proxy path.
function deviceUrl(path: string): URL {
  const base = isNative
    ? useNativeConfig.getState().currentConnection?.url
    : window.location.origin;
  if (!base) throw new Error("No device configured");
  const url = new URL(base);
  url.pathname = url.pathname.replace(/\/+$/, "") + path;
  url.search = "";
  url.hash = "";
  return url;
}

function request(method: string, path: string, body?: object) {
  return fetch(deviceUrl(path), {
    method,
    credentials: "include",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(body),
  });
}

export default {
  GET: (path: string) => request("GET", path),
  POST: (path: string, body?: object) => request("POST", path, body),
  PUT: (path: string, body: object) => request("PUT", path, body),
  DELETE: (path: string, body: object) => request("DELETE", path, body),
  signalingUrl() {
    const url = deviceUrl("/webrtc/signaling/client");
    url.protocol = url.protocol === "https:" ? "wss:" : "ws:";
    return url.href;
  },
};
