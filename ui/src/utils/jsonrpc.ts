export const RpcMethodNotFound = -32601;
export const RpcDisconnected = -32001;
export const RpcTimeout = -32002;
const RpcAborted = -32003;

export interface JsonRpcRequest {
  jsonrpc: string;
  method: string;
  params?: unknown;
}

export interface JsonRpcError {
  code: number;
  message: string;
  data?: string;
}

export type JsonRpcResponse = { jsonrpc: string; id: number } & (
  | { result: unknown }
  | { error: JsonRpcError }
);

export interface CallOptions {
  timeoutMs?: number;
  signal?: AbortSignal;
}

type Callback = (response: JsonRpcResponse) => void;
type Subscriber = (event: JsonRpcRequest) => void;

const videoMethods = new Set([
  "setVideoTuning",
  "getEDID",
  "setEDID",
  "getVideoLogStatus",
  "getVideoSleepMode",
  "setVideoSleepMode",
  "getVideoState",
]);

// One owner for the active control channel. Never queue commands across sessions.
export class JsonRpcClient {
  private channel: RTCDataChannel | null = null;
  private nextId = 0;
  private pending = new Map<number, Callback>();
  private subscribers = new Set<Subscriber>();
  private failsafeReason: () => string;
  private disconnected: () => void;

  constructor(failsafeReason: () => string, disconnected: () => void) {
    this.failsafeReason = failsafeReason;
    this.disconnected = disconnected;
  }

  setChannel(channel: RTCDataChannel | null) {
    if (this.channel === channel) return;
    this.channel?.removeEventListener("message", this.receive);
    this.channel?.removeEventListener("close", this.disconnect);
    this.channel?.removeEventListener("error", this.disconnect);
    this.channel = channel;
    channel?.addEventListener("message", this.receive);
    channel?.addEventListener("close", this.disconnect);
    channel?.addEventListener("error", this.disconnect);

    // A callback may start another request; only fail the old channel's requests.
    for (const [id, finish] of [...this.pending]) {
      finish(failure(id, RpcDisconnected, "RPC channel disconnected"));
    }
  }

  private disconnect = () => {
    this.setChannel(null);
    this.disconnected();
  };

  subscribe(handler: Subscriber) {
    this.subscribers.add(handler);
    return () => {
      this.subscribers.delete(handler);
    };
  }

  private receive = (event: MessageEvent) => {
    let message: JsonRpcRequest | JsonRpcResponse;
    try {
      message = JSON.parse(event.data);
    } catch {
      return;
    }
    if (!message || message.jsonrpc !== "2.0") return;
    if ("error" in message && typeof message.error?.code !== "number") return;
    if ("method" in message) {
      for (const handler of this.subscribers) {
        try {
          handler(message);
        } catch (error) {
          console.error("RPC event handler failed", error);
        }
      }
    } else {
      // Go omits result for successful void methods. The ID alone is sufficient.
      this.pending.get(message.id)?.(message);
    }
  };

  send(
    channel: RTCDataChannel | null,
    method: string,
    params: unknown,
    callback?: Callback,
    { timeoutMs = 30000, signal }: CallOptions = {},
  ) {
    const id = ++this.nextId;
    if (signal?.aborted) {
      callback?.(failure(id, RpcAborted, "RPC request aborted"));
      return;
    }
    if (channel !== this.channel || channel?.readyState !== "open") {
      callback?.(failure(id, RpcDisconnected, "RPC channel is not open"));
      return;
    }
    if (this.failsafeReason() === "video" && videoMethods.has(method)) {
      callback?.(failure(id, -32000, "Method unavailable in failsafe mode (video)"));
      return;
    }

    // Fire-and-forget legacy mouse reports must not allocate timers or queue replies.
    if (callback) {
      const abort = () => this.pending.get(id)?.(failure(id, RpcAborted, "RPC request aborted"));
      signal?.addEventListener("abort", abort, { once: true });
      const timer = setTimeout(() => {
        this.pending.get(id)?.(failure(id, RpcTimeout, "RPC request timed out"));
      }, timeoutMs);
      this.pending.set(id, response => {
        clearTimeout(timer);
        this.pending.delete(id);
        signal?.removeEventListener("abort", abort);
        try {
          callback(response);
        } catch (error) {
          console.error("RPC callback failed", error);
        }
      });
    }
    try {
      channel.send(JSON.stringify({ jsonrpc: "2.0", method, params, id }));
    } catch {
      this.pending.get(id)?.(failure(id, RpcDisconnected, "Failed to send RPC request"));
    }
  }

  call<T>(
    method: string,
    params: unknown = {},
    {
      channel = this.channel,
      timeoutMs = 5000,
      signal,
    }: CallOptions & { channel?: RTCDataChannel | null } = {},
  ): Promise<T> {
    return new Promise((resolve, reject) => {
      this.send(
        channel,
        method,
        params,
        response => {
          if ("error" in response) {
            const { code, data, message } = response.error;
            reject(Object.assign(new Error(data || message), { code, data }));
          } else {
            resolve(response.result as T);
          }
        },
        { timeoutMs, signal },
      );
    });
  }
}

function failure(id: number, code: number, message: string): JsonRpcResponse {
  return { jsonrpc: "2.0", id, error: { code, message, data: message } };
}
