import { rpc } from "@/hooks/stores";

export interface BackendUpdateInfo {
  currentVersion: string;
  latestVersion: string;
  updateAvailable: boolean;
  releaseNotes: string;
  releaseUrl: string;
  debUrl: string;
  canAutoUpdate: boolean;
}

export interface BackendUpdateStatus {
  phase: "" | "checking" | "downloading" | "verifying" | "installing";
  downloaded: number;
  total: number;
  attempt: number;
}

export function getBackendUpdateStatus() {
  return rpc.call<BackendUpdateStatus>("getBackendUpdateStatus");
}

// Allow the device's 30 s GitHub metadata request to finish before the UI gives up.
const BACKEND_UPDATE_RPC_TIMEOUT_MS = 45000;

export function checkBackendUpdate() {
  return rpc.call<BackendUpdateInfo>(
    "checkBackendUpdate",
    {},
    { timeoutMs: BACKEND_UPDATE_RPC_TIMEOUT_MS },
  );
}

export function tryUpdateBackend() {
  // The backend reports progress and outcome via events.
  return rpc.call<void>("tryUpdateBackend", {}, { timeoutMs: BACKEND_UPDATE_RPC_TIMEOUT_MS });
}

export function cancelBackendUpdate() {
  return rpc.call<void>("cancelBackendUpdate", {}, { timeoutMs: 10000 });
}
