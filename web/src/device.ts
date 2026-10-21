import { randomId } from "./id";

const deviceIdKey = "file-fire-device-id";

// deviceId is a random UUID per browser profile, kept in localStorage so it
// survives reloads and browser upgrades. Without storage it lasts only this page.
let fallbackId: string | undefined;
export function deviceId(): string {
  try {
    let id = localStorage.getItem(deviceIdKey);
    if (!id) {
      id = randomId();
      localStorage.setItem(deviceIdKey, id);
    }
    return id;
  } catch {
    return (fallbackId ??= randomId());
  }
}
