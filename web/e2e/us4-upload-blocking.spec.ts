import { closeIdentities } from "./helpers";
import { test, expect } from "@playwright/test";
import { newIdentity, createRoom, joinByLink, sendText } from "./helpers";
test("slow upload does not block text and locks only this identity in this room", async ({
  browser,
}) => {
  const a = await newIdentity(browser),
    b = await newIdentity(browser);
  const room = await createRoom(a.page);
  await joinByLink(b.page, room.inviteUrl);
  const second = await a.context.newPage();
  await second.goto(`/r/${room.roomId}`);
  await expect(second.getByLabel("消息", { exact: true })).toBeEnabled();
  await second.getByLabel("选择附件文件").setInputFiles({
    name: "waiting.bin",
    mimeType: "application/octet-stream",
    buffer: Buffer.from("wait"),
  });
  let release!: () => void;
  const held = new Promise<void>((resolve) => (release = resolve));
  await a.page.route("**/upload/*/items/*", async (route) => {
    await held;
    await route.continue().catch(() => {});
  });
  await a.page.getByLabel("选择附件文件").setInputFiles({
    name: "slow.bin",
    mimeType: "application/octet-stream",
    buffer: Buffer.from("slow"),
  });
  await a.page.getByRole("button", { name: "发送 ↑", exact: true }).click();
  try {
    await expect(
      second.getByRole("button", { name: "＋ 选择文件", exact: true }),
    ).toBeDisabled();
    await second.getByRole("region", {name:"发送消息",exact:true}).evaluate(el => {
      const transfer = new DataTransfer();
      transfer.items.add(new File(["blocked"], "blocked.bin"));
      el.dispatchEvent(new DragEvent("drop", {dataTransfer:transfer,bubbles:true,cancelable:true}));
    });
    await expect(second.getByText("正在发送附件，请稍后再试", {exact:true})).toBeVisible();
    await expect(second.locator(".draft")).toHaveCount(1);
    await expect(
      b.page.getByRole("button", { name: "＋ 选择文件", exact: true }),
    ).toBeEnabled();
    await sendText(a.page, "上传仍可聊天");
    await expect(
      b.page.getByText("上传仍可聊天", { exact: true }),
    ).toBeVisible();
    await second.getByLabel("消息", { exact: true }).fill("另页文字");
    await second.getByRole("button", { name: "发送 ↑", exact: true }).click();
    await expect(b.page.getByText("另页文字", { exact: true })).toBeVisible();
    await expect(second.locator(".draft")).toHaveCount(1);
    expect(await a.page.locator("progress,[role=progressbar]").count()).toBe(0);
  } finally {
    release();
  }
  await expect(
    b.page.locator(".attachment").filter({ hasText: "slow.bin" }),
  ).toBeVisible();
});
test("transient failure recovers once and persistent failure offers manual retry", async ({
  browser,
}) => {
  const a = await newIdentity(browser);
  await createRoom(a.page);
  let count = 0;
  await a.page.route("**/upload/*/items/*", (route) =>
    ++count === 1 ? route.abort() : route.continue(),
  );
  await a.page.getByLabel("选择附件文件").setInputFiles({
    name: "retry.bin",
    mimeType: "application/octet-stream",
    buffer: Buffer.from("retry"),
  });
  await a.page.getByRole("button", { name: "发送 ↑", exact: true }).click();
  await expect(
    a.page.locator(".attachment").filter({ hasText: "retry.bin" }),
  ).toHaveCount(1);
  await a.page.unroute("**/upload/*/items/*");
  count = 0;
  await a.page.route("**/upload/*/items/*", (route) => {
    count++;
    return route.abort();
  });
  await a.page.getByLabel("选择附件文件").setInputFiles({
    name: "failure.bin",
    mimeType: "application/octet-stream",
    buffer: Buffer.from("fail"),
  });
  await a.page.getByRole("button", { name: "发送 ↑", exact: true }).click();
  await expect(
    a.page.getByRole("button", { name: "重试", exact: true }),
  ).toBeVisible({ timeout: 30000 });
  expect(count).toBe(4);
  await a.page.unroute("**/upload/*/items/*");
  await a.page.getByRole("button", { name: "重试", exact: true }).click();
  await expect(
    a.page.locator(".attachment").filter({ hasText: "failure.bin" }),
  ).toHaveCount(1);
});
test("closing the upload owner page releases the other page picker", async ({
  browser,
}) => {
  const a = await newIdentity(browser);
  const room = await createRoom(a.page);
  const tab = await a.context.newPage();
  await tab.goto(`/r/${room.roomId}`);
  await expect(tab.getByLabel("消息", { exact: true })).toBeEnabled();
  let release!: () => void;
  const held = new Promise<void>((resolve) => (release = resolve));
  await a.page.route("**/upload/*/items/*", async (route) => {
    await held;
    await route.continue().catch(() => {});
  });
  try {
    await a.page.getByLabel("选择附件文件").setInputFiles({
      name: "close.bin",
      mimeType: "application/octet-stream",
      buffer: Buffer.from("close"),
    });
    await a.page.getByRole("button", { name: "发送 ↑", exact: true }).click();
    await expect(
      tab.getByRole("button", { name: "＋ 选择文件", exact: true }),
    ).toBeDisabled();
    await a.page.close();
    await expect(
      tab.getByRole("button", { name: "＋ 选择文件", exact: true }),
    ).toBeEnabled();
  } finally {
    release();
  }
});

test.afterEach(closeIdentities);
