// Error codes. Server codes mirror internal/errors (ApiErrCode); negative
// codes are client-side failures that never come from the server.
export const ErrorCode = {
  Unauthenticated: 10000,
  NotMember: 10001,
  Banned: 10002,
  InvalidInvite: 10003,
  InviteUsed: 10004,
  RoomNotFound: 10005,
  RoomDestroyed: 10006,
  UploadBusy: 10007,
  FileTooLarge: 10008,
  RoomQuotaExceeded: 10009,
  DiskFull: 10010,
  TextTooLong: 10011,
  Forbidden: 10012,
  ElectionInProgress: 10013,
  Internal: 10014,
  InvalidRequest: 10015,
  InvalidOrigin: 10016,
  UploadBatchNotFound: 10017,
  UploadItemBusy: 10018,
  UploadOutOfOrder: 10019,
  InvalidConnection: 10020,
  ElectionStale: 10021,
  AlreadyVoted: 10022,
  NotEligible: 10023,
  StorageUnavailable: 10024,
  IdempotencyConflict: 10025,
  NotFound: 10026,
  Network: -1,
  Timeout: -2,
  InvalidResponse: -3,
} as const;
export type ErrorCode = (typeof ErrorCode)[keyof typeof ErrorCode];

// isCode reports whether code is one of codes.
export const isCode = (code: ErrorCode, ...codes: ErrorCode[]) =>
  codes.includes(code);
