import { closeIdentities } from "./helpers";
import { test, expect, type Locator, type Page } from "@playwright/test";
import { newIdentity, createRoom, joinByLink } from "./helpers";
async function tabTo(page: Page, target: Locator) {
  for (let n = 0; n < 60; n++) {
    if (await target.evaluate((el) => el === document.activeElement)) return;
    await page.keyboard.press("Tab");
  }
  throw new Error("Control is not reachable by Tab");
}
async function press(page: Page, target: Locator) {
  await tabTo(page, target);
  await page.keyboard.press("Enter");
}
test("core actions can be completed through keyboard controls", async ({
  browser,
}) => {
  const a = await newIdentity(browser),
    b = await newIdentity(browser);
  await press(a.page, a.page.getByRole("button", { name: "创建会话" }));
  await expect(a.page.getByLabel("消息", { exact: true })).toBeEnabled();
  await press(
    a.page,
    a.page.getByRole("button", { name: "邀请", exact: true }),
  );
  await expect(
    a.page.getByRole("textbox", { name: "邀请链接", exact: true }),
  ).toHaveValue(/#invite=/);
  const invite = await a.page
    .getByRole("textbox", { name: "邀请链接", exact: true })
    .inputValue();
  await press(
    a.page,
    a.page.getByRole("button", { name: "复制链接", exact: true }),
  );
  expect(await a.page.evaluate(() => navigator.clipboard.readText())).toBe(
    invite,
  );
  await a.page.keyboard.press("Escape");
  await tabTo(
    b.page,
    b.page.getByRole("textbox", { name: "已经有邀请？", exact: true }),
  );
  await b.page.keyboard.type(invite);
  await b.page.keyboard.press("Enter");
  await expect(b.page.getByLabel("消息", { exact: true })).toBeEnabled();
  await tabTo(a.page, a.page.getByLabel("消息", { exact: true }));
  await a.page.keyboard.insertText("仅用键盘分享");
  await a.page.keyboard.press("Enter");
  await expect(b.page.locator(".bubble p")).toHaveText("仅用键盘分享");
  await press(
    b.page,
    b.page.getByRole("button", { name: "复制", exact: true }),
  );
  const chosen = a.page.waitForEvent("filechooser");
  await press(
    a.page,
    a.page.getByRole("button", { name: "＋ 选择文件", exact: true }),
  );
  await (
    await chosen
  ).setFiles({
    name: "keyboard.bin",
    mimeType: "application/octet-stream",
    buffer: Buffer.from("keyboard original"),
  });
  await press(
    a.page,
    a.page.getByRole("button", { name: "发送 ↑", exact: true }),
  );
  await expect(
    b.page.getByRole("link", { name: "下载", exact: true }),
  ).toBeVisible();
  const download = b.page.waitForEvent("download");
  await press(b.page, b.page.getByRole("link", { name: "下载", exact: true }));
  await download;
  await press(
    b.page,
    b.page.getByRole("button", { name: "搜索", exact: true }),
  );
  await b.page.keyboard.insertText("仅用键盘分享");
  await expect(b.page.locator(".search-hit")).toBeVisible();
  await press(b.page, b.page.locator(".search-hit"));
  await expect(b.page.locator(".message.highlight")).toBeVisible();
  await b.page.keyboard.press("Escape");
  await press(
    a.page,
    a.page.getByRole("button", { name: "成员", exact: true }),
  );
  await press(
    a.page,
    a.page.getByRole("button", { name: "转移所有权", exact: true }),
  );
  await press(
    a.page,
    a.page
      .getByRole("dialog", { name: "转移所有权", exact: true })
      .getByRole("button", { name: "确认", exact: true }),
  );
  await expect(
    b.page.getByRole("button", { name: "解散", exact: true }),
  ).toBeVisible();
});

test.afterEach(closeIdentities);
