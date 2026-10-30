import { randomId } from "./id";
import { ErrorCode, isCode } from "./errors";
import {
  createContext,
  useContext,
  useEffect,
  useReducer,
  useRef,
  useState,
  type ReactNode,
} from "react";
import { initialState, reducer, needsGapFill, type Action } from "./reducer";
import { ensureIdentity } from "./identity";
import { asError, ApiError, getMessages, getRooms } from "./api";
import { Socket } from "./socket";
import { deviceId } from "./device";
import type {
  AppState,
  ChatMessage,
  ElectionResult,
  Envelope,
  Me,
  MessagePage,
  RoomSnapshot,
} from "./types";
interface Store {
  state: AppState;
  dispatch: (a: Action) => void;
  socket: Socket | null;
  error: string;
  enter: (id: string, secret?: string) => Promise<void>;
  command: <T = Record<string, never>>(
    type: string,
    id?: string,
    payload?: unknown,
  ) => Promise<T>;
  load: (
    id: string,
    query: { before_seq?: number; after_seq?: number; around_seq?: number },
    mode: "messages.older" | "messages.newer" | "messages.window",
    initial?: boolean,
  ) => Promise<void>;
  refreshRooms: () => Promise<void>;
  generation: (id: string) => number;
  resumeSnapshot: (id: string) => Promise<RoomSnapshot>;
}
const Context = createContext<Store | null>(null);
export function StoreProvider({ children }: { children: ReactNode }) {
  const [state, rawDispatch] = useReducer(reducer, initialState);
  const current = useRef(state);
  const [socket, setSocket] = useState<Socket | null>(null);
  const socketRef = useRef<Socket | null>(null);
  const [error, setError] = useState("");
  const revision = useRef(0);
  const filling = useRef(new Map<string, number>());
  function dispatch(action: Action) {
    if (
      action.type === "terminal" ||
      action.type === "join.begin" ||
      action.type === "join.accepted" ||
      action.type === "connection"
    )
      revision.current++;
    current.current = reducer(current.current, action);
    rawDispatch(action);
  }
  const generation = (id: string) => current.current.generations[id] ?? 0;
  async function resumeSnapshot(id: string): Promise<RoomSnapshot> {
    const s = socketRef.current;
    if (!s) throw new ApiError({ code: ErrorCode.Network, message: "连接未就绪" });
    return new Promise((resolve, reject) => {
      const timer = setTimeout(() => {
        unsubscribe();
        reject(
          new ApiError({ code: ErrorCode.Timeout, message: "状态刷新超时，请重试" }),
        );
      }, 10000);
      const unsubscribe = s.on((event) => {
        if (
          event.type === "room.snapshot" &&
          event.room_id === id &&
          socketRef.current === s
        ) {
          clearTimeout(timer);
          unsubscribe();
          resolve(event.payload as RoomSnapshot);
        }
      });
      void command("room.resume", id).catch((error) => {
        clearTimeout(timer);
        unsubscribe();
        reject(error);
      });
    });
  }
  async function refreshRooms() {
    const rev = revision.current;
    const value = await getRooms();
    if (rev === revision.current)
      dispatch({ type: "rooms.set", rooms: value.rooms });
  }
  function terminal(error: unknown, id: string) {
    const e = asError(error);
    if (e.code === ErrorCode.RoomDestroyed || e.code === ErrorCode.RoomNotFound)
      dispatch({
        type: "terminal",
        roomId: id,
        terminal: { kind: "destroyed" },
      });
    else if (e.code === ErrorCode.NotMember || e.code === ErrorCode.Banned)
      dispatch({
        type: "terminal",
        roomId: id,
        terminal: { kind: "removed", reason: e.code === ErrorCode.Banned ? "banned" : "not_member", retry_at: e.retry_at },
      });
  }
  async function command<T = Record<string, never>>(
    type: string,
    id?: string,
    payload: unknown = {},
  ): Promise<T> {
    const s = socketRef.current;
    if (!s) throw new ApiError({ code: ErrorCode.Network, message: "连接未就绪" });
    const gen = id ? generation(id) : 0;
    try {
      return await s.send<T>(type, id, payload);
    } catch (e) {
      if (
        id &&
        gen === generation(id) &&
        !(
          type === "room.join" &&
          isCode(asError(e).code, ErrorCode.InvalidInvite, ErrorCode.InviteUsed)
        )
      )
        terminal(e, id);
      throw e;
    }
  }
  async function load(
    id: string,
    query: { before_seq?: number; after_seq?: number; around_seq?: number },
    mode: "messages.older" | "messages.newer" | "messages.window",
    initial = false,
  ) {
    const gen = generation(id);
    try {
      const page = await getMessages(id, { ...query, limit: 50 });
      dispatch({ type: mode, roomId: id, page, generation: gen, initial });
    } catch (e) {
      if (gen === generation(id)) terminal(e, id);
      throw e;
    }
  }
  async function fill(id: string) {
    const gen = generation(id);
    if (filling.current.get(id) === gen) return;
    filling.current.set(id, gen);
    try {
      let v = current.current.views[id];
      while (v && generation(id) === gen && needsGapFill(v)) {
        const page: MessagePage = await getMessages(id, {
          after_seq: v.newest_contiguous_seq,
          limit: 200,
        });
        dispatch({ type: "messages.newer", roomId: id, page, generation: gen });
        if (!page.has_newer || page.messages.length === 0) break;
        v = current.current.views[id];
      }
    } catch (e) {
      if (gen === generation(id)) terminal(e, id);
    } finally {
      if (filling.current.get(id) === gen) filling.current.delete(id);
    }
  }
  async function enter(id: string, secret?: string) {
    const s = socketRef.current;
    if (!s) throw new ApiError({ message: "连接未就绪" });
    if (current.current.terminal[id]?.kind === "destroyed") return;
    if (secret) {
      const requestId = randomId();
      dispatch({ type: "join.begin", roomId: id, requestId });
      const gen = generation(id);
      try {
        await s.send(
          "room.join",
          id,
          { invite_secret: secret, device_id: deviceId() },
          {
            requestId,
            onAck: () => {
              if (socketRef.current === s && generation(id) === gen)
                dispatch({ type: "join.accepted", roomId: id, requestId });
            },
          },
        );
        if (generation(id) === gen) await refreshRooms();
      } catch (e) {
        if (gen === generation(id)) {
          dispatch({ type: "join.failed", roomId: id, requestId });
          if (!isCode(asError(e).code, ErrorCode.InvalidInvite, ErrorCode.InviteUsed))
            terminal(e, id);
        }
        throw e;
      }
    } else await command("room.resume", id);
  }
  useEffect(() => {
    let alive = true;
    let active: Socket | null = null;
    let roomTimer: ReturnType<typeof setTimeout> | undefined;
    void ensureIdentity()
      .then((me) => {
        if (!alive) return;
        dispatch({ type: "identity", me });
        const s = new Socket();
        active = s;
        socketRef.current = s;
        setSocket(s);
        s.onChange(() => {
          if (!alive || socketRef.current !== s) return;
          dispatch({
            type: "connection",
            status: s.status,
            connectionId: s.connectionId,
          });
        });
        s.on((event: Envelope) => {
          if (!alive || socketRef.current !== s) return;
          const id = event.room_id;
          switch (event.type) {
            case "connection.ready": {
              const ready = event.payload as { user: Me };
              dispatch({ type: "identity", me: ready.user });
              void refreshRooms().catch((e) => setError(asError(e).message));
              for (const room of Object.keys(current.current.views))
                void command("room.resume", room).catch(() => {});
              break;
            }
            case "room.snapshot":
              if (id) {
                dispatch({
                  type: "snapshot",
                  roomId: id,
                  snapshot: event.payload as RoomSnapshot,
                });
                const v = current.current.views[id];
                if (v && !v.initialized) {
                  const gen = generation(id);
                  void getMessages(id, {
                    before_seq: v.snapshot.last_message_seq + 1,
                    limit: 50,
                  })
                    .then((page) => {
                      const old = current.current.views[id];
                      if (gen !== generation(id) || !old || old.initialized)
                        return;
                      dispatch({
                        type: "messages.window",
                        roomId: id,
                        page: {
                          ...page,
                          messages: [
                            ...page.messages,
                            ...old.messages.filter(
                              (m) => m.seq > v.snapshot.last_message_seq,
                            ),
                          ],
                        },
                        initial: true,
                        generation: gen,
                      });
                      void fill(id);
                    })
                    .catch((e) => {
                      if (gen === generation(id)) terminal(e, id);
                    });
                } else void fill(id);
              }
              break;
            case "message.created":
            case "message.updated":
              if (id) {
                dispatch({
                  type: "message.created",
                  roomId: id,
                  message: (event.payload as { message: ChatMessage }).message,
                });
                void fill(id);
              }
              break;
            case "member.removed":
              if (id)
                dispatch({
                  type: "terminal",
                  roomId: id,
                  terminal: {
                    kind: "removed",
                    ...(event.payload as {
                      reason: "left" | "kicked";
                      retry_at: string | null;
                    }),
                  },
                });
              break;
            case "room.destroyed":
              if (id)
                dispatch({
                  type: "terminal",
                  roomId: id,
                  terminal: { kind: "destroyed" },
                });
              break;
            case "rooms.changed":
              clearTimeout(roomTimer);
              roomTimer = setTimeout(
                () =>
                  void refreshRooms().catch((e) =>
                    setError(asError(e).message),
                  ),
                80,
              );
              break;
            case "user.renamed":
              dispatch({ type: "rename", me: event.payload as Me });
              break;
            case "election.result":
              if (id)
                dispatch({
                  type: "election.result",
                  roomId: id,
                  result: event.payload as ElectionResult,
                });
              break;
          }
        });
      })
      .catch((e) => {
        if (alive) setError(asError(e).message);
      });
    return () => {
      alive = false;
      clearTimeout(roomTimer);
      active?.close();
      if (socketRef.current === active) socketRef.current = null;
    };
  }, []);
  return (
    <Context.Provider
      value={{
        state,
        dispatch,
        socket,
        error,
        enter,
        command,
        load,
        refreshRooms,
        generation,
        resumeSnapshot,
      }}
    >
      {children}
    </Context.Provider>
  );
}
export function useStore() {
  const value = useContext(Context);
  if (!value) throw new Error("StoreProvider missing");
  return value;
}
export const useSocket = () => useStore().socket;
