import type { ErrorCode } from "./errors";

export type ID = string;
export type Instant = string;
export interface APIError {
  code: ErrorCode;
  message: string;
  retryable: boolean;
  retry_at: string | null;
}
export interface Me {
  user_id: ID;
  nickname: string;
}
export type Sender = Me;
export interface Attachment {
  id: ID;
  name: string;
  size_bytes: number;
  media_type: string;
  previewable: boolean;
  download_path: string;
  preview_path: string;
}
export interface ChatMessage {
  id: ID;
  room_id: ID;
  seq: number;
  kind: "text" | "image" | "file" | "system";
  sender: Sender | null;
  text: string;
  attachment: Attachment | null;
  client_message_id: ID;
  submission_id: ID;
  created_at: Instant;
}
export interface Member extends Me {
  online: boolean;
  offline_since: Instant | null;
}
export interface ElectionState {
  id: ID;
  phase: "waiting" | "nomination" | "voting";
  round: number;
  deadline: Instant | null;
  candidate_ids: ID[];
  eligible_voter_ids: ID[];
  completed_voter_ids: ID[];
  my_choice: ID | null;
  my_voted: boolean;
}
export interface RoomSnapshot {
  room_id: ID;
  status: "active" | "electing";
  owner_id: ID | null;
  owner_online: boolean;
  last_message_seq: number;
  members: Member[];
  used_bytes: number;
  max_file_bytes: number;
  max_room_bytes: number;
  uploading_user_ids: ID[];
  election: ElectionState | null;
}
export interface UploadItem {
  upload_id: ID;
  client_message_id: ID;
  name: string;
  size_bytes: number;
  status: "pending" | "uploading" | "succeeded" | "failed";
  message: ChatMessage | null;
  error: APIError | null;
}
export interface UploadBatch {
  batch_id: ID;
  submission_id: ID;
  connection_id: ID;
  items: UploadItem[];
}
export interface RoomSummary {
  room_id: ID;
  owner_id: ID | null;
  online_count: number;
  last_message_at: Instant | null;
}
export interface SearchHit {
  seq: number;
  message_id: ID;
  kind: ChatMessage["kind"];
  sender: Sender;
  created_at: Instant;
  snippet: string;
  file_name: string | null;
}
export interface DeviceTraits {
  user_agent: string;
  language: string;
  languages: string[];
  time_zone: string;
  screen: { width: number; height: number; color_depth: number };
  device_pixel_ratio: number;
  hardware_concurrency: number | null;
  platform: string | null;
}
// Body of every HTTP API response; code 0 is success.
export interface ApiResponse<T> {
  code: number;
  message: string;
  data: T;
}
export interface Envelope<T = unknown> {
  v: 1;
  type: string;
  request_id?: ID;
  room_id?: ID;
  payload: T;
}
export type ConnectionStatus = "connecting" | "open" | "reconnecting";
export type RoomTerminal =
  | {
      kind: "removed";
      reason: "left" | "kicked" | "banned" | "not_member";
      retry_at: Instant | null;
    }
  | { kind: "destroyed" };
export interface PendingText {
  client_message_id: ID;
  submission_id: ID;
  text: string;
  state: "sending" | "failed";
  error?: APIError;
}
export interface RoomView {
  snapshot: RoomSnapshot;
  messages: ChatMessage[];
  has_older: boolean;
  has_newer: boolean;
  initialized: boolean;
  newest_contiguous_seq: number;
  detached: boolean;
  pending_text: PendingText[];
}
export interface ElectionResult {
  election_id: ID;
  round: number;
  outcome: "elected" | "next_round" | "random";
  winner_id: ID | null;
  tally: { candidate_id: ID; votes: number }[];
}
export interface AppState {
  me: Me | null;
  connection: { status: ConnectionStatus; connection_id: ID | null };
  rooms: RoomSummary[];
  views: Record<ID, RoomView>;
  terminal: Record<ID, RoomTerminal>;
  generations: Record<ID, number>;
  joins: Record<ID, string>;
  results: Record<ID, ElectionResult>;
}
export interface MessagePage {
  messages: ChatMessage[];
  has_older: boolean;
  has_newer: boolean;
}
