import { ErrorCode } from "./errors";
import { ensureIdentity } from "./identity";
import type {
  APIError,
  ApiResponse,
  MessagePage,
  RoomSummary,
  SearchHit,
  UploadBatch,
  UploadItem,
} from "./types";

export class ApiError extends Error implements APIError {
  code: ErrorCode;
  retryable: boolean;
  retry_at: string | null;
  status: number;

  constructor(error: Partial<APIError>, status = 0) {
    super(error.message || "请求失败，请重试");
    this.code = error.code || ErrorCode.Network;
    this.retryable = error.retryable ?? true;
    this.retry_at = error.retry_at ?? null;
    this.status = status;
  }
}

export function asError(error: unknown): ApiError {
  return error instanceof ApiError
    ? error
    : new ApiError({
        message: error instanceof Error ? error.message : "请求失败，请重试",
      });
}

export async function request<T>(
  method: string,
  path: string,
  body?: unknown,
  signal?: AbortSignal,
  retryIdentity = true,
): Promise<T> {
  let response: Response;
  try {
    response = await fetch(path, {
      method,
      credentials: "same-origin",
      cache: "no-store",
      signal,
      headers:
        body instanceof File
          ? { "Content-Type": "application/octet-stream" }
          : body !== undefined
            ? { "Content-Type": "application/json" }
            : undefined,
      body:
        body instanceof File
          ? body
          : body !== undefined
            ? JSON.stringify(body)
            : undefined,
    });
  } catch (error) {
    if (signal?.aborted) throw error;
    throw asError(error);
  }
  // Every API response is {code, message, data}; code 0 is success and any
  // other code is an ErrorCode with data {retryable, retry_at}.
  const value: ApiResponse<T> | null = await response.json().catch(() => null);
  if (typeof value?.code !== "number")
    throw new ApiError(
      {
        code: ErrorCode.Internal,
        message: "服务器暂时不可用",
        retryable: response.status >= 500,
      },
      response.status,
    );
  if (value.code !== 0) {
    if (value.code === ErrorCode.Unauthenticated && retryIdentity) {
      await ensureIdentity();
      return request(method, path, body, signal, false);
    }
    const data = value.data as Partial<APIError> | null;
    throw new ApiError(
      { ...data, code: value.code as ErrorCode, message: value.message },
      response.status,
    );
  }
  return value.data;
}

const roomPath = (id: string) => `/api/room/${encodeURIComponent(id)}`;
export const getRooms = () =>
  request<{ rooms: RoomSummary[] }>("GET", "/api/room");
export const createInvite = (id: string) =>
  request<{ url: string }>("POST", `${roomPath(id)}/invite`, {});

export function getMessages(
  id: string,
  query: {
    before_seq?: number;
    after_seq?: number;
    around_seq?: number;
    limit?: number;
  },
  signal?: AbortSignal,
) {
  return request<MessagePage>(
    "GET",
    `${roomPath(id)}/message?${new URLSearchParams(Object.entries(query).map(([k, v]) => [k, String(v)]))}`,
    undefined,
    signal,
  );
}

export const search = (
  id: string,
  q: string,
  cursor: string | null,
  signal?: AbortSignal,
) =>
  request<{
    hits: SearchHit[];
    next_cursor: string | null;
  }>(
    "GET",
    `${roomPath(id)}/search?${new URLSearchParams({ q, ...(cursor ? { cursor } : {}) })}`,
    undefined,
    signal,
  );
export const createUploadBatch = (
  id: string,
  body: {
    connection_id: string;
    submission_id: string;
    items: { client_message_id: string; name: string; size_bytes: number }[];
  },
  signal?: AbortSignal,
) => request<UploadBatch>("POST", `${roomPath(id)}/upload`, body, signal);
export const putUploadItem = (
  id: string,
  batch: string,
  item: string,
  file: File,
  signal?: AbortSignal,
) =>
  request<UploadItem>(
    "PUT",
    `${roomPath(id)}/upload/${encodeURIComponent(batch)}/items/${encodeURIComponent(item)}`,
    file,
    signal,
  );
export const getUploadBatch = (
  id: string,
  batch: string,
  signal?: AbortSignal,
) =>
  request<UploadBatch>(
    "GET",
    `${roomPath(id)}/upload/${encodeURIComponent(batch)}`,
    undefined,
    signal,
  );
export const completeUploadBatch = (id: string, batch: string) =>
  request<void>(
    "POST",
    `${roomPath(id)}/upload/${encodeURIComponent(batch)}/complete`,
    {},
  );
