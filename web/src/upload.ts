import { ErrorCode, isCode } from "./errors";
import {
  asError,
  ApiError,
  createUploadBatch,
  putUploadItem,
  getUploadBatch,
  completeUploadBatch,
} from "./api";
import type { APIError, UploadBatch, UploadItem } from "./types";
export interface DraftAttachment {
  local_id: string;
  client_message_id: string;
  file: File;
  preview_url?: string;
  state: "draft" | "acquiring" | "uploading" | "retrying" | "failed";
  attempts: number;
  error?: APIError;
  notice?: "upload_busy";
}
export function classify(error: APIError): "retry" | "final" | "abort_batch" {
  return isCode(error.code, ErrorCode.RoomDestroyed, ErrorCode.RoomNotFound, ErrorCode.NotMember, ErrorCode.Banned)
    ? "abort_batch"
    : error.retryable
      ? "retry"
      : "final";
}
export const backoffMs = (attempt: number) =>
  1000 * 2 ** attempt + Math.random() * 500;
export function pause(ms: number, signal: AbortSignal) {
  return new Promise<void>((resolve, reject) => {
    signal.throwIfAborted();
    const abort = () => {
      clearTimeout(timer);
      reject(signal.reason);
    };
    const timer = setTimeout(() => {
      signal.removeEventListener("abort", abort);
      resolve();
    }, ms);
    signal.addEventListener("abort", abort, { once: true });
  });
}
interface Options {
  roomId: string;
  connectionId: () => string | Promise<string>;
  submissionId: string;
  items: DraftAttachment[];
  onChange: (item: DraftAttachment, done?: boolean) => void;
  signal: AbortSignal;
  wait?: (ms: number, signal: AbortSignal) => Promise<void>;
}
export async function runBatch({
  roomId,
  connectionId,
  submissionId,
  items,
  onChange,
  signal,
  wait = pause,
}: Options) {
  const update = (
    d: DraftAttachment,
    state: DraftAttachment["state"],
    error?: APIError,
    done = false,
  ) => {
    Object.assign(d, { state, error });
    onChange({ ...d }, done);
  };
  // The wire contract caps a batch at 100 items; larger selections use sequential batches.
  for (let start = 0; start < items.length; start += 100) {
    const group = items.slice(start, start + 100);
    let batch: UploadBatch | undefined;
    let revision = 0;
    const create = async () => {
      let failure: unknown;
      for (let n = 0; n < 4; n++) {
        signal.throwIfAborted();
        try {
          return await createUploadBatch(
            roomId,
            {
              connection_id: await connectionId(),
              submission_id: revision
                ? `${submissionId}-${start}-${revision}`
                : `${submissionId}-${start}`,
              items: group.map((d) => ({
                client_message_id: d.client_message_id,
                name: d.file.name,
                size_bytes: d.file.size,
              })),
            },
            signal,
          );
        } catch (e) {
          failure = e;
          if (!asError(e).retryable || n === 3) throw e;
          await wait(backoffMs(n), signal);
        }
      }
      throw failure;
    };
    try {
      for (const d of group) update(d, "acquiring");
      try {
        batch = await create();
      } catch (e) {
        const err = asError(e);
        if (err.code === ErrorCode.UploadBusy) {
          for (const d of items.slice(start)) {
            d.notice = "upload_busy";
            update(d, "draft");
          }
          return;
        }
        throw e;
      }
      for (const d of group) {
        signal.throwIfAborted();
        let remote = batch.items.find(
          (i) => i.client_message_id === d.client_message_id,
        );
        if (!remote)
          throw new ApiError({
            code: ErrorCode.InvalidResponse,
            message: "上传响应缺少文件",
            retryable: false,
          });
        if (remote.status === "succeeded") {
          update(d, "uploading", undefined, true);
          continue;
        }
        if (
          remote.status === "failed" &&
          remote.error &&
          !remote.error.retryable
        ) {
          update(d, "failed", remote.error);
          continue;
        }
        while (d.attempts < 4) {
          signal.throwIfAborted();
          d.attempts++;
          update(d, "uploading");
          try {
            remote = await putUploadItem(
              roomId,
              batch.batch_id,
              remote.upload_id,
              d.file,
              signal,
            );
            if (remote.status !== "succeeded")
              throw new ApiError(
                remote.error ?? {
                  code: ErrorCode.Network,
                  message: "等待上传确认",
                  retryable: true,
                },
              );
            update(d, "uploading", undefined, true);
            break;
          } catch (e) {
            if (signal.aborted) throw e;
            let err = asError(e);
            if (classify(err) === "abort_batch") throw err;
            if (
              classify(err) === "final" &&
              err.code !== ErrorCode.UploadBatchNotFound
            ) {
              update(d, "failed", err);
              break;
            }
            update(d, "retrying", err);
            await wait(backoffMs(Math.min(d.attempts - 1, 2)), signal);
            if (
              isCode(err.code, ErrorCode.Network, ErrorCode.Timeout, ErrorCode.UploadItemBusy, ErrorCode.UploadBatchNotFound)
            ) {
              let confirmed: UploadItem | undefined;
              try {
                for (let poll = 0; poll < 60; poll++) {
                  signal.throwIfAborted();
                  try {
                    const status = await getUploadBatch(
                      roomId,
                      batch.batch_id,
                      signal,
                    );
                    confirmed = status.items.find(
                      (i) => i.client_message_id === d.client_message_id,
                    );
                    if (!confirmed)
                      throw new ApiError({
                        code: ErrorCode.InvalidResponse,
                        message: "无法确认上传结果",
                        retryable: false,
                      });
                    if (confirmed.status !== "uploading") break;
                  } catch (queryError) {
                    if (!asError(queryError).retryable) throw queryError;
                    if (poll === 59) throw queryError;
                  }
                  await wait(1000, signal);
                }
                if (confirmed?.status === "uploading" || !confirmed)
                  throw new ApiError({
                    code: ErrorCode.Timeout,
                    message: "无法确认上传结果，请稍后手动重试",
                    retryable: false,
                  });
              } catch (queryError) {
                err = asError(queryError);
                if (err.code === ErrorCode.UploadBatchNotFound) {
                  revision++;
                  batch = await create();
                  confirmed = batch.items.find(
                    (i) => i.client_message_id === d.client_message_id,
                  );
                } else {
                  if (classify(err) === "abort_batch") throw err;
                  update(d, "failed", err);
                  break;
                }
              }
              if (confirmed?.status === "succeeded") {
                update(d, "uploading", undefined, true);
                break;
              }
              if (confirmed) {
                remote = confirmed;
                if (confirmed.error && !confirmed.error.retryable) {
                  update(d, "failed", confirmed.error);
                  break;
                }
              }
            }
            if (d.attempts >= 4) {
              update(d, "failed", err);
              break;
            }
          }
        }
      }
    } catch (e) {
      if (signal.aborted) throw e;
      const err = asError(e);
      if (classify(err) === "abort_batch") throw err;
      for (const d of group) if (d.state !== "failed") update(d, "failed", err);
    } finally {
      if (batch)
        await completeUploadBatch(roomId, batch.batch_id).catch(() => {});
    }
  }
}
