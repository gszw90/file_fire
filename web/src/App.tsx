import { useEffect, useState } from "react";
import { StoreProvider, useStore } from "./store";
import { ToastProvider } from "./components/Toast";
import Home from "./pages/Home";
import Room from "./pages/Room";
import { Flame } from "./components/Icon";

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
  const status = state.connection.status;
  return (
    <div className={roomId ? "app in-room" : "app"}>
      <header className="brand">
        <a
          href="/"
          onClick={(e) => {
            e.preventDefault();
            navigate("/");
          }}
        >
          <Flame />
          File Fire
        </a>
        {status !== "open" && (
          <span className={`connection ${status}`} role="status">
            {status === "connecting" ? "连接中…" : "连接已中断，正在重连…"}
          </span>
        )}
        <span className="identity" title="当前昵称">
          {state.me?.nickname ?? "正在初始化身份…"}
        </span>
      </header>
      {error && (
        <p className="app-error" role="alert">
          {error}
        </p>
      )}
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
    </div>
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
