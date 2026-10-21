import { closeIdentities } from "./helpers";
import { test, expect } from "@playwright/test";
import {
  newIdentity,
  createRoom,
  sendText,
  confirm,
  joinByLink,
} from "./helpers";
test("multi-room subscriptions, independent drafts, re-entry and global leave", async ({
  browser,
}) => {
  const a = await newIdentity(browser);
  const first = await createRoom(a.page);
  await a.page.locator(".brand a").click();
  const second = await createRoom(a.page);
  await a.page
    .locator(".room-sidebar a")
    .filter({ hasText: first.roomId.slice(0, 8) })
    .click();
  const tab = await a.context.newPage();
  await tab.goto(`/r/${first.roomId}`);
  await expect(tab.getByLabel("消息", { exact: true })).toBeEnabled();
  await a.page.getByLabel("消息", { exact: true }).fill("页面独立草稿");
  await expect(tab.getByLabel("消息", { exact: true })).toHaveValue("");
  await sendText(tab, "另页消息");
  await expect(
    a.page.locator(".bubble p").filter({ hasText: "另页消息" }),
  ).toHaveCount(1);
  await a.page.getByRole("button", { name: "离开", exact: true }).click();
  await confirm(a.page, "确认离开");
  await expect(tab).toHaveURL(/\/$/);
  await expect(a.page.locator("nav")).not.toContainText(
    first.roomId.slice(0, 8),
  );
  await expect(a.page.locator("nav")).toContainText(second.roomId.slice(0, 8));
  await a.page.close();
  await tab.close();
  const reopened = await a.context.newPage();
  await reopened.goto("/");
  await reopened
    .getByRole("link")
    .filter({ hasText: second.roomId.slice(0, 8) })
    .click();
  await expect(reopened.getByLabel("消息", { exact: true })).toBeEnabled();
});
test("simultaneous first-load pages receive exactly one anonymous identity", async ({
  browser,
}) => {
  const context = await browser.newContext({
    baseURL: process.env.E2E_BASE_URL || "http://localhost:8080",
  });
  try {
    const pages = await Promise.all([context.newPage(), context.newPage()]);
    const ids: string[] = [];
    for (const page of pages)
      page.on("websocket", (ws) =>
        ws.on("framereceived", (frame) => {
          const event = JSON.parse(frame.payload.toString());
          if (event.type === "connection.ready")
            ids.push(event.payload.user.user_id);
        }),
      );
    await Promise.all(pages.map((page) => page.goto("/")));
    await expect.poll(() => ids.length).toBe(2);
    expect(new Set(ids).size).toBe(1);
  } finally {
    await context.close();
  }
});
test("switching retains entered subscriptions but a home-only page does not restore them", async ({
  browser,
}) => {
  const a = await newIdentity(browser),
    b = await newIdentity(browser);
  const name = (await a.page.locator(".identity").textContent())!;
  const room = await createRoom(a.page);
  await joinByLink(b.page, room.inviteUrl);
  await b.page.getByRole("button", { name: "成员", exact: true }).click();
  const member = b.page.locator(".member").filter({ hasText: name });
  await a.page.locator(".brand a").click();
  await createRoom(a.page);
  await expect(member).toContainText("在线");
  await a.page.close();
  const home = await a.context.newPage();
  await home.goto("/");
  await expect(member).toContainText("离线", { timeout: 10000 });
  await expect(
    home.getByRole("link").filter({ hasText: room.roomId.slice(0, 8) }),
  ).toBeVisible();
  await home
    .getByRole("link")
    .filter({ hasText: room.roomId.slice(0, 8) })
    .click();
  await expect(member).toContainText("在线");
});

test.afterEach(closeIdentities);
