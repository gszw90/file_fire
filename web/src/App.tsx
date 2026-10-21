import { useEffect, useState } from "react";
import { StoreProvider, useStore } from "./store";
import { ToastProvider } from "./components/Toast";
import Home from "./pages/Home";
import Room from "./pages/Room";

export function navigate(path: string) {
  history.pushState(null, "", path);
  window.dispatchEvent(new PopStateEvent("popstate"));
}
export function roomIdFromPath(pathname: string): string | null {
  const match = /^\/r\/([^/]+)$/.exec(pathname);
  if (!match) return null;
  try {
    return decodeURIComponent(match[1]);
  } catch {
    return null;
  }
}

function Shell() {
  const [location, setLocation] = useState(
    () => window.location.pathname + window.location.hash,
  );
  const { state, error } = useStore();
  useEffect(() => {
    const update = () =>
      setLocation(window.location.pathname + window.location.hash);
    window.addEventListener("popstate", update);
    window.addEventListener("hashchange", update);
    return () => {
      window.removeEventListener("popstate", update);
      window.removeEventListener("hashchange", update);
    };
  }, []);
  const roomId = roomIdFromPath(location.split("#")[0]);
  useEffect(() => {
    if (!roomId && window.location.pathname !== "/") {
      history.replaceState(null, "", "/");
      setLocation("/");
    }
  }, [roomId, location]);
  return (
    <>
      <header className="brand">
        <a
          href="/"
          onClick={(e) => {
            e.preventDefault();
            navigate("/");
          }}
        >
          <span className="brand-icon">F</span> FILE FIRE
        </a>
        <span>即刻分享 · 自然消散</span>
        <span className="identity">
          {state.me?.nickname ?? "正在初始化身份…"}
        </span>
      </header>
      {state.connection.status !== "open" && (
        <div className="connection" role="status">
          {state.connection.status === "connecting"
            ? "连接中…"
            : "连接已中断，正在重连…"}
        </div>
      )}
      {error && <p role="alert">{error}</p>}
      {roomId ? (
        <Room
          key={roomId}
          roomId={roomId}
          invite={
            new URLSearchParams(window.location.hash.slice(1)).get("invite") ??
            undefined
          }
        />
      ) : (
        <Home />
      )}
      <footer>临时会话，完整分享。文件与消息将在会话结束后消失。</footer>
    </>
  );
}

export default function App() {
  return (
    <StoreProvider>
      <ToastProvider>
        <Shell />
      </ToastProvider>
    </StoreProvider>
  );
}
