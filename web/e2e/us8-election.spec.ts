import { closeIdentities } from "./helpers";
import { test, expect } from "@playwright/test";
import {
  newIdentity,
  createRoom,
  joinByLink,
  invite,
  confirm,
  rename,
  sendText,
} from "./helpers";
test("nomination, private vote across tabs, result and management", async ({
  browser,
}) => {
  test.setTimeout(240000);
  const a = await newIdentity(browser),
    b = await newIdentity(browser),
    c = await newIdentity(browser);
  await rename(b.page, "候选乙");
  await rename(c.page, "候选丙");
  const room = await createRoom(a.page);
  await joinByLink(b.page, room.inviteUrl);
  const next = await invite(a.page);
  await next.dialog.getByRole("button", { name: "关闭邀请" }).click();
  await joinByLink(c.page, next.url);
  const tab = await b.context.newPage();
  await tab.goto(`/r/${room.roomId}`);
  await a.page.getByRole("button", { name: "离开", exact: true }).click();
  await confirm(a.page, "确认离开");
  await b.page.getByRole("button", { name: "报名", exact: true }).click();
  await c.page.getByRole("button", { name: "报名", exact: true }).click();
  await sendText(b.page, "竞选期间仍可交流");
  await expect(
    c.page.getByText("竞选期间仍可交流", { exact: true }),
  ).toBeVisible();
  await expect(
    b.page.getByRole("button", { name: "投票", exact: true }),
  ).toBeVisible({ timeout: 90000 });
  await b.page.getByRole("radio", { name: "候选丙", exact: true }).check();
  await b.page.getByRole("button", { name: "投票", exact: true }).click();
  await expect(
    tab.getByText("你已投票：候选丙", { exact: true }),
  ).toBeVisible();
  await c.page.getByRole("radio", { name: "候选丙", exact: true }).check();
  await c.page.getByRole("button", { name: "投票", exact: true }).click();
  await expect(
    c.page.getByRole("button", { name: "解散", exact: true }),
  ).toBeVisible();
});
test("return after all members disconnect starts a fresh nomination", async ({
  browser,
}) => {
  const a = await newIdentity(browser),
    b = await newIdentity(browser),
    c = await newIdentity(browser);
  const room = await createRoom(a.page);
  const snapshots: import("../src/types").RoomSnapshot[] = [];
  b.page.on("websocket", (ws) =>
    ws.on("framereceived", (frame) => {
      const e = JSON.parse(frame.payload.toString());
      if (e.type === "room.snapshot") snapshots.push(e.payload);
    }),
  );
  await joinByLink(b.page, room.inviteUrl);
  const next = await invite(a.page);
  await next.dialog.getByRole("button", { name: "关闭邀请" }).click();
  await joinByLink(c.page, next.url);
  await a.page.getByRole("button", { name: "离开", exact: true }).click();
  await confirm(a.page, "确认离开");
  await expect(
    b.page.getByRole("button", { name: "报名", exact: true }),
  ).toBeVisible();
  const old = [...snapshots].reverse().find((s) => s.election)?.election?.id;
  expect(old).toBeTruthy();
  await b.page.getByRole("button", { name: "报名", exact: true }).click();
  await b.page.close();
  await c.page.close();
  await expect
    .poll(
      async () => {
        const response = await b.context.request.get("/api/room", {
          headers: {
            Origin: process.env.E2E_BASE_URL || "http://localhost:8080",
          },
        });
        const rows = (await response.json()).rooms;
        return rows.find((r: { room_id: string }) => r.room_id === room.roomId)
          ?.online_count;
      },
      { timeout: 10000 },
    )
    .toBe(0);
  await new Promise((resolve) => setTimeout(resolve, 1100));
  const returned = await b.context.newPage();
  let fresh: import("../src/types").RoomSnapshot | undefined;
  returned.on("websocket", (ws) =>
    ws.on("framereceived", (frame) => {
      const e = JSON.parse(frame.payload.toString());
      if (e.type === "room.snapshot") fresh = e.payload;
    }),
  );
  await returned.goto(`/r/${room.roomId}`);
  await expect(
    returned.getByRole("button", { name: "报名", exact: true }),
  ).toBeVisible();
  expect(fresh?.election?.id).not.toBe(old);
  expect(fresh?.election?.phase).toBe("nomination");
  expect(fresh?.election?.candidate_ids).toEqual([]);
  expect(fresh?.election?.completed_voter_ids).toEqual([]);
  expect(
    Date.parse(fresh?.election?.deadline ?? "") - Date.now(),
  ).toBeGreaterThan(50000);
});

test.afterEach(closeIdentities);
