import { closeIdentities } from "./helpers";
import { test, expect } from "@playwright/test";
import {
  newIdentity,
  createRoom,
  joinByLink,
  invite,
  rename,
  confirm,
} from "./helpers";
test("owner permissions, kick across tabs, transfer and dissolve", async ({
  browser,
}) => {
  const a = await newIdentity(browser),
    b = await newIdentity(browser),
    c = await newIdentity(browser);
  await rename(b.page, "被踢成员");
  await rename(c.page, "接任者");
  const room = await createRoom(a.page);
  await joinByLink(b.page, room.inviteUrl);
  const next = await invite(a.page);
  await next.dialog.getByRole("button", { name: "关闭邀请" }).click();
  await joinByLink(c.page, next.url);
  const tab = await b.context.newPage();
  await tab.goto(`/r/${room.roomId}`);
  expect(
    await b.page.getByRole("button", { name: "解散", exact: true }).count(),
  ).toBe(0);
  await a.page.getByRole("button", { name: "成员", exact: true }).click();
  await a.page
    .locator(".member")
    .filter({ hasText: "被踢成员" })
    .getByRole("button", { name: "踢出", exact: true })
    .click();
  await confirm(a.page, "确认");
  await expect(
    b.page.getByRole("heading", { name: "被移出会话", exact: true }),
  ).toBeVisible();
  await expect(
    tab.getByRole("heading", { name: "被移出会话", exact: true }),
  ).toBeVisible();
  await a.page
    .locator(".member")
    .filter({ hasText: "接任者" })
    .getByRole("button", { name: "转移所有权", exact: true })
    .click();
  await confirm(a.page, "确认");
  await expect(
    c.page.getByRole("button", { name: "解散", exact: true }),
  ).toBeVisible();
  await expect(
    a.page.getByRole("button", { name: "解散", exact: true }),
  ).toHaveCount(0);
  await c.page.getByRole("button", { name: "解散", exact: true }).click();
  await expect(c.page.getByRole("dialog")).toContainText(
    "将立即删除所有消息和文件，所有成员退出，无法恢复。",
  );
  await confirm(c.page, "确认解散");
  await expect(
    a.page.getByRole("heading", { name: "会话已结束", exact: true }),
  ).toBeVisible();
  await expect(
    c.page.getByRole("heading", { name: "会话已结束", exact: true }),
  ).toBeVisible();
});
test("a grace-period target can be refused without transferring ownership", async ({
  browser,
}) => {
  const a = await newIdentity(browser),
    b = await newIdentity(browser);
  const events: unknown[] = [];
  a.page.on("websocket", (ws) =>
    ws.on("framereceived", (f) => {
      const e = JSON.parse(f.payload.toString());
      if (e.type === "command.error" || e.type === "room.snapshot")
        events.push({
          type: e.type,
          code: e.payload.code,
          message: e.payload.message,
          owner_id: e.payload.owner_id,
          status: e.payload.status,
        });
    }),
  );
  a.page.on("pageerror", (e) => events.push({ pageerror: e.message }));
  await a.page.reload();
  await rename(b.page, "即将离线");
  await joinByLink(b.page, (await createRoom(a.page)).inviteUrl);
  await a.page.getByRole("button", { name: "成员", exact: true }).click();
  await b.page.close();
  await a.page.getByRole("button", { name: "转移所有权", exact: true }).click();
  await confirm(a.page, "确认");
  try {
    await expect(
      a.page.getByText("对方已离线，无法转移", { exact: true }),
    ).toBeVisible();
    await expect(
      a.page.getByRole("button", { name: "解散", exact: true }),
    ).toBeVisible();
  } finally {
    await test.info().attach("transfer-events", {
      body: JSON.stringify(events),
      contentType: "application/json",
    });
  }
});

test.afterEach(closeIdentities);
