import { afterEach, expect, it, vi } from "vitest";
import { ensureIdentity } from "../src/identity";
import { ErrorCode } from "../src/errors";

afterEach(() => vi.unstubAllGlobals());

it("explains an Origin mismatch instead of suggesting a refresh", async () => {
  vi.stubGlobal("fetch", vi.fn().mockResolvedValue(new Response(JSON.stringify({
    code: ErrorCode.InvalidOrigin, message: "请求来源无效", data: { retryable: false, retry_at: null },
  }))));
  await expect(ensureIdentity()).rejects.toThrow("访问地址不受支持");
});

it("preserves a server initialization error", async () => {
  vi.stubGlobal("fetch", vi.fn().mockResolvedValue(new Response(JSON.stringify({
    code: ErrorCode.StorageUnavailable, message: "服务器暂时不可用", data: { retryable: true, retry_at: null },
  }))));
  await expect(ensureIdentity()).rejects.toThrow("服务器暂时不可用");
});

it("handles a non-JSON proxy failure", async () => {
  vi.stubGlobal("fetch", vi.fn().mockResolvedValue(new Response("Bad Gateway", { status: 502 })));
  await expect(ensureIdentity()).rejects.toThrow("无法初始化身份，请稍后重试");
});
