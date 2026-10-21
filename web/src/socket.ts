import { randomId } from "./id";
import { ErrorCode } from "./errors";
import { ApiError } from "./api";
import type { ConnectionStatus, Envelope } from "./types";
type Pending = {
  resolve: (value: unknown) => void;
  reject: (error: ApiError) => void;
  timer: ReturnType<typeof setTimeout>;
  onAck?: () => void;
};
export class Socket {
  status: ConnectionStatus = "connecting";
  connectionId: string | null = null;
  private ws: WebSocket | null = null;
  private stopped = false;
  private attempt = 0;
  private retry?: ReturnType<typeof setTimeout>;
  private pending = new Map<string, Pending>();
  private listeners = new Set<(event: Envelope) => void>();
  private changes = new Set<() => void>();
  constructor() {
    this.connect();
  }
  on(listener: (event: Envelope) => void) {
    this.listeners.add(listener);
    return () => {
      this.listeners.delete(listener);
    };
  }
  onChange(listener: () => void) {
    this.changes.add(listener);
    return () => {
      this.changes.delete(listener);
    };
  }
  private changed() {
    for (const listener of this.changes) listener();
  }
  private connect() {
    if (this.stopped) return;
    const ws = new WebSocket(
      `${location.protocol === "https:" ? "wss" : "ws"}://${location.host}/ws`,
    );
    this.ws = ws;
    ws.onmessage = (event) => {
      if (this.ws !== ws || this.stopped) return;
      let message: Envelope;
      try {
        message = JSON.parse(event.data);
      } catch {
        ws.close();
        return;
      }
      if (message.v !== 1) return;
      if (message.type === "connection.ready") {
        this.connectionId = (
          message.payload as { connection_id: string }
        ).connection_id;
        this.status = "open";
        this.attempt = 0;
        this.changed();
      }
      if (message.type === "command.ack" || message.type === "command.error") {
        const p = this.pending.get(message.request_id ?? "");
        if (p) {
          clearTimeout(p.timer);
          this.pending.delete(message.request_id!);
          if (message.type === "command.ack") {
            p.onAck?.();
            p.resolve(message.payload);
          } else p.reject(new ApiError(message.payload as ApiError));
        }
      }
      for (const listener of this.listeners) listener(message);
    };
    ws.onclose = () => {
      if (this.ws !== ws) return;
      this.connectionId = null;
      this.status = "reconnecting";
      this.changed();
      for (const p of this.pending.values()) {
        clearTimeout(p.timer);
        p.reject(
          new ApiError({
            code: ErrorCode.Network,
            message: "连接已中断",
            retryable: true,
          }),
        );
      }
      this.pending.clear();
      if (!this.stopped)
        this.retry = setTimeout(
          () => this.connect(),
          Math.min(30000, 1000 * 2 ** this.attempt++) *
            (0.8 + Math.random() * 0.4),
        );
    };
    ws.onerror = () => ws.close();
  }
  send<T = Record<string, never>>(
    type: string,
    roomId?: string,
    payload: unknown = {},
    options?: { requestId?: string; onAck?: () => void },
  ): Promise<T> {
    if (this.status !== "open" || this.ws?.readyState !== WebSocket.OPEN)
      return Promise.reject(
        new ApiError({
          code: ErrorCode.Network,
          message: "连接未就绪，请稍后重试",
          retryable: true,
        }),
      );
    const id = options?.requestId ?? randomId();
    return new Promise<T>((resolve, reject) => {
      const timer = setTimeout(() => {
        this.pending.delete(id);
        reject(
          new ApiError({
            code: ErrorCode.Timeout,
            message: "未收到确认，请重试",
            retryable: true,
          }),
        );
      }, 10000);
      this.pending.set(id, {
        resolve: (value) => resolve(value as T),
        reject,
        timer,
        onAck: options?.onAck,
      });
      this.ws!.send(
        JSON.stringify({
          v: 1,
          type,
          request_id: id,
          ...(roomId ? { room_id: roomId } : {}),
          payload,
        }),
      );
    });
  }
  close() {
    this.stopped = true;
    clearTimeout(this.retry);
    for (const p of this.pending.values()) {
      clearTimeout(p.timer);
      p.reject(
        new ApiError({
          code: ErrorCode.Network,
          message: "页面已关闭",
          retryable: false,
        }),
      );
    }
    this.pending.clear();
    this.ws?.close();
    this.ws = null;
    this.listeners.clear();
    this.changes.clear();
  }
}
