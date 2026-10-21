import type {
  AppState,
  RoomView,
  RoomSnapshot,
  RoomSummary,
  RoomTerminal,
  PendingText,
  ChatMessage,
  Me,
  ConnectionStatus,
  MessagePage,
  ElectionResult,
} from "./types";
export const initialState: AppState = {
  me: null,
  connection: { status: "connecting", connection_id: null },
  rooms: [],
  views: {},
  terminal: {},
  generations: {},
  joins: {},
  results: {},
};
type Scoped = { roomId: string; generation?: number };
export type Action =
  | ((
      | { type: "snapshot"; snapshot: RoomSnapshot }
      | { type: "message.created"; message: ChatMessage }
      | {
          type: "messages.older" | "messages.newer" | "messages.window";
          page: MessagePage;
          initial?: boolean;
        }
      | { type: "text.pending"; pending: PendingText }
      | { type: "text.failed"; id: string; error: PendingText["error"] }
      | { type: "terminal"; terminal: RoomTerminal }
      | {
          type: "join.begin" | "join.accepted" | "join.failed";
          requestId: string;
        }
      | { type: "election.result"; result: ElectionResult }
    ) &
      Scoped)
  | { type: "identity" | "rename"; me: Me }
  | {
      type: "connection";
      status: ConnectionStatus;
      connectionId: string | null;
    }
  | { type: "rooms.set"; rooms: RoomSummary[]; revision?: number };
export const needsGapFill = (v: RoomView) =>
  v.initialized &&
  !v.detached &&
  v.snapshot.last_message_seq > v.newest_contiguous_seq;
const merge = (a: ChatMessage[], b: ChatMessage[]) =>
  [...new Map([...a, ...b].map((m) => [m.id, m])).values()].sort(
    (a, b) => a.seq - b.seq,
  );
export function reducer(state: AppState, action: Action): AppState {
  if (action.type === "identity" || action.type === "rename")
    return { ...state, me: action.me };
  if (action.type === "connection")
    return {
      ...state,
      connection: { status: action.status, connection_id: action.connectionId },
      views:
        action.status === "open"
          ? state.views
          : Object.fromEntries(
              Object.entries(state.views).map(([id, view]) => [
                id,
                {
                  ...view,
                  pending_text: view.pending_text.map((p) => ({
                    ...p,
                    state: "failed" as const,
                  })),
                },
              ]),
            ),
      generations:
        action.connectionId !== state.connection.connection_id
          ? Object.fromEntries(
              Object.keys({ ...state.generations, ...state.views }).map(
                (id) => [id, (state.generations[id] ?? 0) + 1],
              ),
            )
          : state.generations,
    };
  if (action.type === "rooms.set")
    return {
      ...state,
      rooms: action.rooms.filter((r) => !state.terminal[r.room_id]),
    };
  if (!("roomId" in action)) return state;
  const id = action.roomId;
  if (
    action.generation !== undefined &&
    action.generation !== (state.generations[id] ?? 0)
  )
    return state;
  if (action.type === "terminal") {
    if (state.terminal[id]?.kind === "destroyed") return state;
    const views = { ...state.views };
    delete views[id];
    const joins = { ...state.joins };
    delete joins[id];
    const results = { ...state.results };
    delete results[id];
    return {
      ...state,
      views,
      joins,
      results,
      rooms: state.rooms.filter((r) => r.room_id !== id),
      terminal: { ...state.terminal, [id]: action.terminal },
      generations: {
        ...state.generations,
        [id]: (state.generations[id] ?? 0) + 1,
      },
    };
  }
  if (action.type === "join.begin") {
    if (state.terminal[id]?.kind === "destroyed") return state;
    return {
      ...state,
      joins: { ...state.joins, [id]: action.requestId },
      generations: {
        ...state.generations,
        [id]: (state.generations[id] ?? 0) + 1,
      },
    };
  }
  if (action.type === "join.accepted" || action.type === "join.failed") {
    if (state.joins[id] !== action.requestId) return state;
    const joins = { ...state.joins };
    delete joins[id];
    if (action.type === "join.failed") return { ...state, joins };
    const terminal = { ...state.terminal };
    if (terminal[id]?.kind === "destroyed") return state;
    delete terminal[id];
    const views = { ...state.views };
    delete views[id];
    return { ...state, terminal, views, joins };
  }
  if (state.terminal[id]) return state;
  if (action.type === "election.result")
    return { ...state, results: { ...state.results, [id]: action.result } };
  let view = state.views[id];
  if (action.type === "snapshot") {
    view = view
      ? { ...view, snapshot: action.snapshot }
      : {
          snapshot: action.snapshot,
          messages: [],
          has_older: false,
          has_newer: false,
          initialized: false,
          newest_contiguous_seq: action.snapshot.last_message_seq,
          detached: false,
          pending_text: [],
        };
  } else if (!view) return state;
  else if (action.type === "message.created") {
    const messages = view.detached
      ? view.messages
      : merge(view.messages, [action.message]);
    let seq = view.newest_contiguous_seq;
    const all = new Set(messages.map((m) => m.seq));
    while (all.has(seq + 1)) seq++;
    view = {
      ...view,
      messages,
      newest_contiguous_seq: seq,
      pending_text: view.pending_text.filter(
        (p) => p.client_message_id !== action.message.client_message_id,
      ),
    };
  } else if (action.type === "text.pending")
    view = {
      ...view,
      pending_text: [
        ...view.pending_text.filter(
          (p) => p.client_message_id !== action.pending.client_message_id,
        ),
        action.pending,
      ],
    };
  else if (action.type === "text.failed")
    view = {
      ...view,
      pending_text: view.pending_text.map((p) =>
        p.client_message_id === action.id
          ? { ...p, state: "failed", error: action.error }
          : p,
      ),
    };
  else if (
    action.type === "messages.older" ||
    action.type === "messages.newer" ||
    action.type === "messages.window"
  ) {
    const page = action.page;
    const replace = action.type === "messages.window";
    const messages = replace
      ? merge([], page.messages)
      : merge(view.messages, page.messages);
    let seq = replace
      ? (messages.at(-1)?.seq ?? 0)
      : view.newest_contiguous_seq;
    const all = new Set(messages.map((m) => m.seq));
    while (all.has(seq + 1)) seq++;
    const confirmed = new Set(messages.map((m) => m.client_message_id));
    view = {
      ...view,
      messages,
      initialized: true,
      pending_text: view.pending_text.filter(
        (p) => !confirmed.has(p.client_message_id),
      ),
      has_older:
        action.type !== "messages.newer" ? page.has_older : view.has_older,
      has_newer:
        action.type !== "messages.older" ? page.has_newer : view.has_newer,
      newest_contiguous_seq: seq,
      detached: replace
        ? !action.initial && page.has_newer
        : view.detached && page.has_newer,
    };
  }
  return { ...state, views: { ...state.views, [id]: view } };
}
