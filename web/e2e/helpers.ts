import {
  test,
  expect,
  type Browser,
  type BrowserContext,
  type Page,
} from "@playwright/test";
import { performance } from "node:perf_hooks";
const contexts: BrowserContext[] = [];
export async function closeIdentities() {
  await Promise.all(contexts.splice(0).map((context) => context.close()));
}
export async function newIdentity(browser: Browser) {
  const context = await browser.newContext({
    baseURL: process.env.E2E_BASE_URL || "http://localhost:8080",
    permissions: ["clipboard-read", "clipboard-write"],
  });
  contexts.push(context);
  const page = await context.newPage();
  await page.goto("/");
  await expect(page.getByRole("button", { name: "创建会话" })).toBeEnabled();
  return { context, page };
}
export async function invite(page: Page) {
  await page.getByRole("button", { name: "邀请", exact: true }).click();
  const dialog = page.getByRole("dialog", { name: "邀请加入会话" });
  await expect(
    dialog.getByRole("textbox", { name: "邀请链接", exact: true }),
  ).toHaveValue(/#invite=/);
  const url = await dialog
    .getByRole("textbox", { name: "邀请链接", exact: true })
    .inputValue();
  return { dialog, url };
}
export async function createRoom(page: Page) {
  await page.getByRole("button", { name: "创建会话" }).click();
  await expect(page.getByLabel("消息", { exact: true })).toBeEnabled();
  const roomId = new URL(page.url()).pathname.split("/")[2];
  const { dialog, url } = await invite(page);
  await dialog.getByRole("button", { name: "关闭邀请" }).click();
  return { roomId, inviteUrl: url };
}
export async function joinByLink(page: Page, url: string) {
  await page.goto(url);
  await expect(page.getByLabel("消息", { exact: true })).toBeEnabled();
  await expect.poll(() => page.url()).not.toContain("#invite=");
}
export async function sendText(page: Page, text: string) {
  await page.getByLabel("消息", { exact: true }).fill(text);
  await page.getByLabel("消息", { exact: true }).press("Enter");
}
export async function rename(page: Page, name: string) {
  await page.getByRole("button", { name: "修改昵称" }).click();
  await page.getByLabel("昵称", { exact: true }).fill(name);
  await page.getByRole("button", { name: "保存", exact: true }).click();
  await expect(page.locator(".identity")).toHaveText(name);
}
export async function confirm(page: Page, name: string) {
  await page
    .getByRole("dialog")
    .getByRole("button", { name, exact: true })
    .click();
}
export async function seedMessages(
  page: Page,
  roomId: string,
  texts: string[],
) {
  await page.evaluate(
    async ({ roomId, texts }) => {
      const socket = new WebSocket(
        `${location.protocol === "https:" ? "wss" : "ws"}://${location.host}/ws`,
      );
      let n = 0;
      const pending = new Map<
        string,
        { resolve: (v: unknown) => void; reject: (e: unknown) => void }
      >();
      const ready = new Promise<void>((resolve) => {
        socket.onmessage = (e) => {
          const event = JSON.parse(e.data);
          if (event.type === "connection.ready") resolve();
          const p = pending.get(event.request_id);
          if (p) {
            pending.delete(event.request_id);
            if (event.type === "command.error") p.reject(event.payload);
            else if (event.type === "command.ack") p.resolve(event.payload);
          }
        };
      });
      function send(type: string, payload: unknown) {
        const request_id = `seed-${++n}`;
        return new Promise((resolve, reject) => {
          pending.set(request_id, { resolve, reject });
          socket.send(
            JSON.stringify({
              v: 1,
              type,
              room_id: roomId,
              request_id,
              payload,
            }),
          );
        });
      }
      try {
        await ready;
        await send("room.resume", {});
        for (const text of texts)
          await send("message.send", {
            text,
            client_message_id: crypto.randomUUID(),
            submission_id: crypto.randomUUID(),
          });
      } finally {
        socket.close();
      }
    },
    { roomId, texts },
  );
}
export async function measured(
  label: string,
  action: () => Promise<void>,
  condition: () => Promise<void>,
  limit: number,
) {
  const start = performance.now();
  await action();
  await condition();
  const elapsed = performance.now() - start;
  await test.info().attach(label, {
    body: JSON.stringify({ label, elapsed_ms: elapsed, limit_ms: limit }),
    contentType: "application/json",
  });
  expect(elapsed, label).toBeLessThanOrEqual(limit);
  return elapsed;
}
export const png = Buffer.from(
  "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+jf1sAAAAASUVORK5CYII=",
  "base64",
);
export async function blankIdentity(browser: Browser) {
  const context = await browser.newContext({
    baseURL: process.env.E2E_BASE_URL || "http://localhost:8080",
    permissions: ["clipboard-read", "clipboard-write"],
  });
  contexts.push(context);
  return { context, page: await context.newPage() };
}
