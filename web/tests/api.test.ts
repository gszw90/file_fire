import { ErrorCode } from "../src/errors";
import { afterEach, expect, it, vi } from "vitest";
vi.mock("../src/identity", () => ({
  ensureIdentity: vi.fn().mockResolvedValue({ user_id: "u", nickname: "n" }),
}));
import { ensureIdentity } from "../src/identity";
import { request, putUploadItem, createInvite } from "../src/api";
afterEach(() => {
  vi.unstubAllGlobals();
  vi.clearAllMocks();
});
it("sends raw File bytes with no manually supplied content length", async () => {
  const fetch = vi.fn().mockResolvedValue(
    new Response(JSON.stringify({ code: 0, message: "success", data: {} })),
  );
  vi.stubGlobal("fetch", fetch);
  const file = new File(["original"], "a.bin");
  await putUploadItem("r", "b", "i", file);
  const init = fetch.mock.calls[0][1];
  expect(init.body).toBe(file);
  expect(init.headers).toEqual({ "Content-Type": "application/octet-stream" });
  expect(init.credentials).toBe("same-origin");
});
it("uses POST for new independent invites", async () => {
  const fetch = vi.fn().mockResolvedValue(
    new Response(
      JSON.stringify({ code: 0, message: "success", data: { url: "/r/r#invite=secret" } }),
    ),
  );
  vi.stubGlobal("fetch", fetch);
  await createInvite("r");
  expect(fetch.mock.calls[0][0]).toBe("/api/room/r/invite");
  expect(fetch.mock.calls[0][1]).toMatchObject({ method: "POST", body: "{}" });
});
it("reinitializes an unauthenticated identity once without a retry loop", async () => {
  const fetch = vi.fn().mockImplementation(() =>
    Promise.resolve(
      new Response(
        JSON.stringify({
          code: ErrorCode.Unauthenticated,
          message: "login",
          data: { retryable: false, retry_at: null },
        }),
      ),
    ),
  );
  vi.stubGlobal("fetch", fetch);
  await expect(request("GET", "/api/room")).rejects.toMatchObject({
    code: ErrorCode.Unauthenticated,
  });
  expect(fetch).toHaveBeenCalledTimes(2);
  expect(ensureIdentity).toHaveBeenCalledTimes(1);
});
