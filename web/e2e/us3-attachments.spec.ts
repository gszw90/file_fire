import { closeIdentities } from "./helpers";
import { test, expect } from "@playwright/test";
import { readFile } from "node:fs/promises";
import { newIdentity, createRoom, joinByLink, sendText, png } from "./helpers";
test("local drafts, text-only Enter, original downloads and native file cards", async ({
  browser,
}) => {
  const a = await newIdentity(browser),
    b = await newIdentity(browser);
  await joinByLink(b.page, (await createRoom(a.page)).inviteUrl);
  const bin = Buffer.from("original\0bytes");
  await a.page.getByLabel("选择附件文件").setInputFiles([
    { name: "picture.png", mimeType: "image/png", buffer: png },
    { name: "document.bin", mimeType: "application/octet-stream", buffer: bin },
  ]);
  await expect(a.page.locator(".draft")).toHaveCount(2);
  expect(await b.page.locator(".attachment").count()).toBe(0);
  await sendText(a.page, "文字先行");
  await expect(a.page.locator(".draft")).toHaveCount(2);
  await a.page.getByRole("button", { name: "发送 ↑", exact: true }).click();
  await expect(b.page.locator(".attachment")).toHaveCount(2);
  for (const [name, bytes] of [
    ["picture.png", png],
    ["document.bin", bin],
  ] as const) {
    const card = b.page.locator(".attachment").filter({ hasText: name });
    const pending = b.page.waitForEvent("download");
    await card.getByRole("link", { name: "下载" }).click();
    const download = await pending;
    expect(await readFile((await download.path())!)).toEqual(bytes);
  }
  expect(
    await b.page.getByRole("button", { name: /撤回|删除消息/ }).count(),
  ).toBe(0);
});
test("paste and drag prepare local attachments without clearing text", async ({
  browser,
}) => {
  const a = await newIdentity(browser);
  await createRoom(a.page);
  await a.page.getByLabel("消息", { exact: true }).fill("配套文字");
  await a.page.getByLabel("消息", { exact: true }).evaluate((el, bytes) => {
    const transfer = new DataTransfer();
    transfer.items.add(
      new File([new Uint8Array(bytes)], "pasted.png", { type: "image/png" }),
    );
    el.dispatchEvent(
      new ClipboardEvent("paste", { clipboardData: transfer, bubbles: true }),
    );
  }, Array.from(png));
  await a.page
    .getByRole("region", { name: "发送消息", exact: true })
    .evaluate((el) => {
      const transfer = new DataTransfer();
      transfer.items.add(
        new File(["dragged original"], "dragged.bin", {
          type: "application/octet-stream",
        }),
      );
      el.dispatchEvent(
        new DragEvent("drop", {
          dataTransfer: transfer,
          bubbles: true,
          cancelable: true,
        }),
      );
    });
  await expect(a.page.locator(".draft")).toHaveCount(2);
  await expect(a.page.getByLabel("消息", { exact: true })).toHaveValue(
    "配套文字",
  );
  await a.page
    .getByRole("button", { name: "移除 pasted.png", exact: true })
    .click();
  await expect(a.page.locator(".draft")).toHaveCount(1);
  await a.page.getByRole("button", { name: "发送 ↑", exact: true }).click();
  await expect(a.page.locator(".attachment")).toContainText("dragged.bin");
  await expect(a.page.locator(".bubble p")).toHaveText("配套文字");
});

test.afterEach(closeIdentities);
