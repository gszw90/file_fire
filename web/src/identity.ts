import type { ApiResponse, Me } from "./types";
import { ErrorCode } from "./errors";
export async function ensureIdentity(): Promise<Me> {
  const init = async () => {
    const response = await fetch("/api/identity", {
      method: "POST",
      credentials: "same-origin",
      headers: { "Content-Type": "application/json" },
      body: "{}",
      cache: "no-store",
    });
    const body: ApiResponse<Me> | null = await response.json().catch(() => null);
    if (body?.code !== 0) {
      if (body?.code === ErrorCode.InvalidOrigin) {
        throw new Error("访问地址不受支持，请使用本机 IP、localhost 或 127.0.0.1 和配置的端口访问");
      }
      throw new Error(body?.message || "无法初始化身份，请稍后重试");
    }
    return body.data;
  };
  return navigator.locks
    ? navigator.locks.request("file-fire-identity", init)
    : init();
}
