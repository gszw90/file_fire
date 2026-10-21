import { closeIdentities } from "./helpers";
import { test, expect } from "@playwright/test";
import {
  newIdentity,
  createRoom,
  joinByLink,
  invite,
  rename,
  sendText,
  confirm,
} from "./helpers";
test("one-use link, QR, nickname snapshots, and same-page rejoin", async ({
  browser,
}) => {
  const a = await newIdentity(browser),
    b = await newIdentity(browser),
    c = await newIdentity(browser);
  await rename(a.page, "分享者");
  const room = await createRoom(a.page);
  await sendText(a.page, "旧昵称消息");
  await joinByLink(b.page, room.inviteUrl);
  await expect(
    b.page.locator(".message-meta strong").filter({ hasText: "分享者" }),
  ).toBeVisible();
  await c.page.goto(room.inviteUrl);
  await expect(
    c.page.getByText("邀请已使用，请获取新链接", { exact: true }),
  ).toBeVisible();
  const { dialog, url } = await invite(a.page);
  expect(url).not.toBe(room.inviteUrl);
  await dialog.getByRole("tab", { name: "邀请二维码" }).click();
  await expect(dialog.getByAltText("邀请二维码")).toBeVisible();
  await expect(dialog.locator(".qr small")).toHaveText(url);
  await dialog.getByRole("tab", { name: "邀请链接", exact: true }).click();
  await dialog.getByRole("button", { name: "复制链接" }).click();
  expect(await a.page.evaluate(() => navigator.clipboard.readText())).toBe(url);
  await dialog.getByRole("button", { name: "关闭邀请" }).click();
  await joinByLink(c.page, url);
  await b.page.reload();
  await expect(b.page.getByLabel("消息", { exact: true })).toBeEnabled();
  await b.page.getByRole("button", { name: "离开", exact: true }).click();
  await confirm(b.page, "确认离开");
  await b.page.goto(`/r/${room.roomId}`);
  await expect(
    b.page.getByText("你已不是该会话成员，请获取新的邀请链接", { exact: true }),
  ).toBeVisible();
  const next = await invite(a.page);
  await next.dialog.getByRole("button", { name: "关闭邀请" }).click();
  await joinByLink(b.page, next.url);
  await expect(b.page.getByText("旧昵称消息", { exact: true })).toBeVisible();
});
test("rename updates other pages and members while historical sender names stay unchanged", async ({
  browser,
}) => {
  const a = await newIdentity(browser),
    b = await newIdentity(browser);
  const oldName = (await a.page.locator(".identity").textContent())!;
  const room = await createRoom(a.page);
  await joinByLink(b.page, room.inviteUrl);
  await sendText(a.page, "昵称快照");
  const tab = await a.context.newPage();
  await tab.goto("/");
  await a.page.locator(".brand a").click();
  await rename(a.page, "改名后");
  await expect(tab.locator(".identity")).toHaveText("改名后");
  await b.page.getByRole("button", { name: "成员", exact: true }).click();
  await expect(
    b.page.locator(".member").filter({ hasText: "改名后" }),
  ).toBeVisible();
  await expect(
    b.page
      .locator(".message")
      .filter({ hasText: "昵称快照" })
      .locator(".message-meta strong"),
  ).toHaveText(oldName);
});

test.afterEach(closeIdentities);
