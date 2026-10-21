import { closeIdentities } from "./helpers";
import { test, expect } from "@playwright/test";
import {
  newIdentity,
  createRoom,
  joinByLink,
  seedMessages,
  sendText,
} from "./helpers";
test("older history, stable anchor, search unloaded context and no forced scrolling", async ({
  browser,
}) => {
  test.setTimeout(120000);
  const a = await newIdentity(browser),
    b = await newIdentity(browser);
  const room = await createRoom(a.page);
  await seedMessages(
    a.page,
    room.roomId,
    Array.from({ length: 300 }, (_, i) =>
      i === 0 ? "needle-001" : `history-${i}`,
    ),
  );
  await joinByLink(b.page, room.inviteUrl);
  const log = b.page.getByRole("log");
  for (
    let i = 0;
    i < 8 &&
    !(await b.page.getByText("needle-001", { exact: true }).isVisible());
    i++
  ) {
    const count = await b.page.locator("[data-message-id]").count();
    const anchor = await log.evaluate((el) => {
      el.scrollTop = 0;
      const first = el.querySelector<HTMLElement>("[data-message-id]")!;
      return {
        id: first.dataset.messageId,
        top: first.getBoundingClientRect().top,
      };
    });
    await expect
      .poll(() => b.page.locator("[data-message-id]").count())
      .toBeGreaterThan(count);
    const after = await b.page
      .locator(`[data-message-id="${anchor.id}"]`)
      .evaluate((el) => el.getBoundingClientRect().top);
    expect(Math.abs(after - anchor.top)).toBeLessThanOrEqual(3);
  }
  await expect(b.page.getByText("needle-001", { exact: true })).toBeVisible();
  await sendText(a.page, "新消息不会强制滚动");
  await expect(
    b.page.getByRole("button", { name: "有新消息 ↓" }),
  ).toBeVisible();
  await b.page.getByRole("button", { name: "搜索", exact: true }).click();
  await b.page.getByRole("searchbox").fill("needle-001");
  await b.page.locator(".search-hit").click();
  await expect(b.page.locator(".message.highlight")).toContainText(
    "needle-001",
  );
  await b.page.getByRole("searchbox").fill("zzz-none");
  await expect(
    b.page.getByText("没有找到匹配的消息", { exact: true }),
  ).toBeVisible();
});

test.afterEach(closeIdentities);
