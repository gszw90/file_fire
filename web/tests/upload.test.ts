import { ErrorCode } from "../src/errors";
import { describe, it, expect, vi, beforeEach } from "vitest";
vi.mock("../src/api", async () => {
  const original =
    await vi.importActual<typeof import("../src/api")>("../src/api");
  return {
    ...original,
    createUploadBatch: vi.fn(),
    putUploadItem: vi.fn(),
    getUploadBatch: vi.fn(),
    completeUploadBatch: vi.fn().mockResolvedValue(undefined),
  };
});
import * as api from "../src/api";
import { runBatch, classify, type DraftAttachment } from "../src/upload";
import type { UploadBatch, UploadItem } from "../src/types";
const drafts = (): DraftAttachment[] =>
  [1, 2].map((n) => ({
    local_id: String(n),
    client_message_id: "c" + n,
    file: new File(["x"], "x.bin"),
    state: "draft",
    attempts: 0,
  }));
const item = (
  id = "c1",
  status: UploadItem["status"] = "pending",
): UploadItem => ({
  upload_id: id,
  client_message_id: id,
  name: "x.bin",
  size_bytes: 1,
  status,
  message: null,
  error: null,
});
const batch: UploadBatch = {
  batch_id: "b",
  submission_id: "s",
  connection_id: "conn",
  items: [item(), item("c2")],
};
const error = (code: ErrorCode, retryable = false) =>
  new api.ApiError({ code, retryable, message: String(code) });
beforeEach(() => {
  vi.clearAllMocks();
  vi.mocked(api.createUploadBatch).mockResolvedValue(batch);
  vi.mocked(api.putUploadItem).mockImplementation(async (_r, _b, id) =>
    item(id, "succeeded"),
  );
  vi.mocked(api.getUploadBatch).mockResolvedValue(batch);
});
async function run(items = drafts(), wait = async () => {}) {
  const changes: DraftAttachment[] = [];
  await runBatch({
    roomId: "r",
    connectionId: () => "conn",
    submissionId: "s",
    items,
    onChange: (d) => changes.push({ ...d }),
    signal: new AbortController().signal,
    wait,
  });
  return changes;
}
describe("upload runner", () => {
  it("keeps drafts on busy", async () => {
    vi.mocked(api.createUploadBatch).mockRejectedValue(error(ErrorCode.UploadBusy));
    const result = await run();
    expect(
      result
        .slice(-2)
        .every((d) => d.state === "draft" && d.notice === "upload_busy"),
    ).toBe(true);
    expect(api.putUploadItem).not.toHaveBeenCalled();
  });
  it("retries exactly four attempts then continues next item", async () => {
    vi.mocked(api.putUploadItem).mockImplementation(async (_r, _b, id) => {
      if (id === "c1") throw error(ErrorCode.Network, true);
      return item(id, "succeeded");
    });
    vi.mocked(api.getUploadBatch).mockResolvedValue({
      ...batch,
      items: [item("c1", "failed"), item("c2")],
    });
    const result = await run();
    expect(api.putUploadItem).toHaveBeenCalledTimes(5);
    expect(result.some((d) => d.state === "failed" && d.attempts === 4)).toBe(
      true,
    );
    expect(api.completeUploadBatch).toHaveBeenCalledWith("r", "b");
  });
  it("does not retry a final rejection", async () => {
    vi.mocked(api.putUploadItem).mockRejectedValue(error(ErrorCode.FileTooLarge));
    await run([drafts()[0]]);
    expect(api.putUploadItem).toHaveBeenCalledTimes(1);
  });
  it("queries an uncertain result without publishing twice", async () => {
    vi.mocked(api.putUploadItem).mockRejectedValue(error(ErrorCode.Network, true));
    vi.mocked(api.getUploadBatch).mockResolvedValue({
      ...batch,
      items: [item("c1", "succeeded")],
    });
    await run([drafts()[0]]);
    expect(api.putUploadItem).toHaveBeenCalledTimes(1);
  });
  it("stops the batch on termination", async () => {
    vi.mocked(api.putUploadItem).mockRejectedValue(error(ErrorCode.RoomDestroyed));
    await expect(run()).rejects.toMatchObject({ code: ErrorCode.RoomDestroyed });
    expect(api.putUploadItem).toHaveBeenCalledTimes(1);
    expect(api.completeUploadBatch).toHaveBeenCalled();
  });
  it("does not upload already successful or finally rejected creation items", async () => {
    vi.mocked(api.createUploadBatch).mockResolvedValue({
      ...batch,
      items: [
        item("c1", "succeeded"),
        { ...item("c2", "failed"), error: error(ErrorCode.FileTooLarge) },
      ],
    });
    const changes = await run();
    expect(api.putUploadItem).not.toHaveBeenCalled();
    expect(changes.some((d) => d.state === "failed")).toBe(true);
  });
  it("recovers a missing batch with original message ids", async () => {
    vi.mocked(api.putUploadItem).mockRejectedValueOnce(error(ErrorCode.Network, true));
    vi.mocked(api.getUploadBatch).mockRejectedValueOnce(
      error(ErrorCode.UploadBatchNotFound),
    );
    await run([drafts()[0]]);
    expect(api.createUploadBatch).toHaveBeenCalledTimes(2);
    expect(
      vi.mocked(api.createUploadBatch).mock.calls[1][1].items[0]
        .client_message_id,
    ).toBe("c1");
  });
  it("waits while original stream is uploading", async () => {
    vi.mocked(api.putUploadItem).mockRejectedValueOnce(error(ErrorCode.Network, true));
    vi.mocked(api.getUploadBatch)
      .mockResolvedValueOnce({ ...batch, items: [item("c1", "uploading")] })
      .mockResolvedValueOnce({ ...batch, items: [item("c1", "succeeded")] });
    await run([drafts()[0]]);
    expect(api.putUploadItem).toHaveBeenCalledTimes(1);
  });
  it("classifies terminal and final errors", () => {
    expect(classify(error(ErrorCode.NotMember))).toBe("abort_batch");
    expect(classify(error(ErrorCode.DiskFull))).toBe("final");
  });
});
it("a busy later chunk restores every unstarted attachment to draft", async () => {
  const items = Array.from({ length: 201 }, (_, n) => ({
    ...drafts()[0],
    local_id: String(n),
    client_message_id: `c${n}`,
  }));
  const remaining = new Map(
    items.map((d) => [
      d.local_id,
      { ...d, state: "acquiring" as DraftAttachment["state"] },
    ]),
  );
  vi.mocked(api.createUploadBatch)
    .mockImplementationOnce(async (_room, body) => ({
      ...batch,
      items: body.items.map((d) => ({
        ...item(d.client_message_id),
        name: d.name,
        size_bytes: d.size_bytes,
      })),
    }))
    .mockRejectedValueOnce(error(ErrorCode.UploadBusy));
  await runBatch({
    roomId: "r",
    connectionId: () => "conn",
    submissionId: "s",
    items,
    signal: new AbortController().signal,
    onChange: (d, done) => {
      if (done) remaining.delete(d.local_id);
      else remaining.set(d.local_id, { ...d });
    },
    wait: async () => {},
  });
  expect(remaining.size).toBe(101);
  expect(
    [...remaining.values()].every(
      (d) => d.state === "draft" && d.notice === "upload_busy",
    ),
  ).toBe(true);
});
