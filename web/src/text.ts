import type { Sender, Me, Member } from "./types";
export const MAX_TEXT = 10000;
export const codePointLength = (s: string) => [...s].length;
export function formatBytes(n: number): string {
  const value = Math.max(0, n);
  const units = ["B", "KB", "MB", "GB"];
  const i = Math.min(3, Math.floor(Math.log10(Math.max(1, value)) / 3));
  return `${Number((value / 1000 ** i).toFixed(2))} ${units[i]}`;
}
export function splitHighlight(
  text: string,
  keyword: string,
): { text: string; match: boolean }[] {
  if (!keyword) return [{ text, match: false }];
  const lower = (s: string) => s.replace(/[A-Z]/g, (c) => c.toLowerCase());
  const hay = lower(text),
    needle = lower(keyword);
  const parts: { text: string; match: boolean }[] = [];
  let start = 0,
    index = 0;
  while ((index = hay.indexOf(needle, start)) !== -1) {
    if (index > start)
      parts.push({ text: text.slice(start, index), match: false });
    parts.push({
      text: text.slice(index, index + keyword.length),
      match: true,
    });
    start = index + keyword.length;
  }
  if (start < text.length)
    parts.push({ text: text.slice(start), match: false });
  return parts;
}

export function senderNickname(sender: Sender | null, me: Me | null, members: Member[] = []): string {
 if (!sender) return "";
 if (sender.user_id === me?.user_id) return me.nickname;
 return members.find(member => member.user_id === sender.user_id)?.nickname ?? sender.nickname;
}
