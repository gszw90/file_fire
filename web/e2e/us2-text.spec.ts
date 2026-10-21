import { closeIdentities } from "./helpers";
import { test, expect } from "@playwright/test";
import { newIdentity, createRoom, joinByLink, sendText } from "./helpers";
test("text keyboard, code points, clipboard fallback, IME and safe rendering", async ({
  browser,
}) => {
  const a = await newIdentity(browser),
    b = await newIdentity(browser);
  await joinByLink(b.page, (await createRoom(a.page)).inviteUrl);
  const input = a.page.getByLabel("消息", { exact: true });
  await input.fill("line1");
  await input.press("Shift+Enter");
  await input.press("l");
  await input.press("Enter");
  await expect(b.page.locator(".bubble p")).toHaveText("line1\nl");
  await b.page.getByRole("button", { name: "复制", exact: true }).click();
  expect(await b.page.evaluate(() => navigator.clipboard.readText())).toBe(
    "line1\nl",
  );
  await b.page.evaluate(() =>
    Object.defineProperty(navigator, "clipboard", {
      configurable: true,
      value: { writeText: () => Promise.reject(new Error("denied")) },
    }),
  );
  await b.page.getByRole("button", { name: "复制", exact: true }).click();
  await expect(
    b.page.getByText("复制失败，请选中文字手动复制", { exact: true }),
  ).toBeVisible();
  await sendText(a.page, "<img src=x onerror=alert(1)>");
  await expect(
    b.page.getByText("<img src=x onerror=alert(1)>", { exact: true }),
  ).toBeVisible();
  expect(await b.page.locator(".bubble img").count()).toBe(0);
  await input.fill("a".repeat(10001));
  await expect(
    a.page.getByRole("button", { name: "发送 ↑", exact: true }),
  ).toBeDisabled();
  await input.fill("输入法");
  await input.dispatchEvent("keydown", {
    key: "Enter",
    code: "Enter",
    isComposing: true,
  });
  await expect(input).toHaveValue("输入法");
});

test.afterEach(closeIdentities);
