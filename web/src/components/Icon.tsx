import { useId, type CSSProperties } from "react";
const paths = {
  search: "M11 4a7 7 0 1 0 0 14 7 7 0 0 0 0-14Zm9 16-4.35-4.35",
  users:
    "M16 19v-1a4 4 0 0 0-4-4H7a4 4 0 0 0-4 4v1M9.5 10a3 3 0 1 0 0-6 3 3 0 0 0 0 6Zm11.5 9v-1a4 4 0 0 0-3-3.87M15.5 4.13a3 3 0 0 1 0 5.74",
  link: "M10 14a4.5 4.5 0 0 0 6.4.4l3-3a4.5 4.5 0 0 0-6.4-6.4l-1.7 1.7M14 10a4.5 4.5 0 0 0-6.4-.4l-3 3a4.5 4.5 0 0 0 6.4 6.4l1.7-1.7",
  clip: "m20.5 11.5-8.6 8.6a5.5 5.5 0 0 1-7.8-7.8l8.6-8.6a3.7 3.7 0 0 1 5.2 5.2l-8.6 8.6a1.8 1.8 0 0 1-2.6-2.6l7.9-7.9",
  send: "M5 12h13M12 5l7 7-7 7",
  down: "M12 4v12m-5-5 5 5 5-5M5 20h14",
  close: "M6 6l12 12M18 6 6 18",
  menu: "M4 7h16M4 12h16M4 17h10",
  plus: "M12 5v14M5 12h14",
  exit: "M14 4h4a2 2 0 0 1 2 2v12a2 2 0 0 1-2 2h-4M10 16l-4-4 4-4M6 12h10",
  file: "M14 3H7a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h10a2 2 0 0 0 2-2V8l-5-5Zm0 0v5h5",
  chevron: "m9 6 6 6-6 6",
  edit: "M4 20h4L19 9l-4-4L4 16v4Zm9-13 4 4",
};
export type IconName = keyof typeof paths;
export default function Icon({ name }: { name: IconName }) {
  return (
    <svg className="icon" viewBox="0 0 24 24" aria-hidden="true">
      <path d={paths[name]} />
    </svg>
  );
}
// Flame mark: the brand, and the reminder that rooms burn out.
export function Flame() {
  const id = useId();
  return (
    <span className="logo-mark" aria-hidden="true">
      <svg className="flame" viewBox="0 0 24 24">
        <defs>
          <linearGradient id={id} x1="0" y1="0" x2="0" y2="1">
            <stop offset="0" stopColor="#7fd6e8" />
            <stop offset="1" stopColor="#3fb5b0" />
          </linearGradient>
        </defs>
        <path
          fill={`url(#${id})`}
          d="M12 2c1 3.5 5.5 6 5.5 11a5.5 5.5 0 0 1-11 0c0-2.6 1.4-4.2 2.6-5.3.2 1.6.9 2.7 2 3.2C10.6 8 11 5 12 2Z"
        />
      </svg>
    </span>
  );
}
// Home hero: a file drifting up from an open box, light as paper.
export function HomeArt() {
  return (
    <svg className="art" viewBox="0 0 160 120" aria-hidden="true">
      <circle cx="122" cy="30" r="18" fill="#fff3c4" />
      <circle cx="30" cy="34" r="6" fill="#e3f5f3" />
      <circle cx="140" cy="78" r="4" fill="#d6ecfb" />
      <g transform="rotate(-8 79 47)">
        <path d="M58 22h30l12 12v38H58Z" fill="#fff" />
        <path d="M88 22v12h12M66 42h22M66 52h26M66 62h16" />
      </g>
      <path d="M28 70h104l-10 38H38Z" fill="#e3f5f3" />
      <path d="M52 88h56M112 12v8M108 16h8M24 56v6M21 59h6" />
    </svg>
  );
}
// Empty room: a speech bubble waiting for its first message.
export function EmptyArt() {
  return (
    <svg className="art" viewBox="0 0 120 96" aria-hidden="true">
      <circle cx="92" cy="22" r="12" fill="#fff3c4" />
      <circle cx="20" cy="70" r="5" fill="#d6ecfb" />
      <path
        d="M24 26a10 10 0 0 1 10-10h44a10 10 0 0 1 10 10v26a10 10 0 0 1-10 10H50l-14 12V62h-2a10 10 0 0 1-10-10Z"
        fill="#e3f5f3"
      />
      <path d="M40 34h34M40 44h22" />
      <path d="M100 52l8-3-3 8M92 64l13-12" />
    </svg>
  );
}
// Stable soft hue per room, so rooms are recognisable without reading ids.
export function RoomToken({
  roomId,
  name,
}: {
  roomId: string;
  name?: string;
}) {
  let hash = 0;
  for (const c of roomId) hash = (hash * 31 + c.charCodeAt(0)) >>> 0;
  return (
    <span
      className="room-token"
      style={{ "--hue": hash % 360 } as CSSProperties}
      aria-hidden="true"
    >
      {name ? [...name][0] : roomId.slice(0, 2).toUpperCase()}
    </span>
  );
}
