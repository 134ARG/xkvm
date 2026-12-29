import { useCallback, useEffect } from "react";

import { rpc, useRTCStore } from "@hooks/stores";
import type { CallOptions, JsonRpcRequest, JsonRpcResponse } from "@/utils/jsonrpc";

export { RpcMethodNotFound, type JsonRpcRequest, type JsonRpcResponse } from "@/utils/jsonrpc";

export function useJsonRpc(onRequest?: (event: JsonRpcRequest) => void) {
  const channel = useRTCStore(state => state.rpcDataChannel);
  useEffect(() => {
    if (onRequest) return rpc.subscribe(onRequest);
  }, [onRequest]);

  // Keep the channel identity in the closure: effects refresh on reconnect and
  // delayed UI actions cannot accidentally send their command to a new peer.
  const send = useCallback(
    (method: string, params: unknown, callback?: (resp: JsonRpcResponse) => void) =>
      rpc.send(channel, method, params, callback),
    [channel],
  );
  const call = useCallback(
    <T>(method: string, params?: unknown, options?: CallOptions) =>
      rpc.call<T>(method, params, { ...options, channel }),
    [channel],
  );
  return { send, call, ready: channel?.readyState === "open" };
}
