import { test, expect } from "@playwright/test";
import { mockContract } from "./contract-harness";
async function room(page: import("@playwright/test").Page) {
  await page.goto("/");
  await page.getByRole("button", { name: "创建会话" }).click();
  await expect(page.getByLabel("消息", { exact: true })).toBeEnabled();
}
test("contract UI: anonymous home, keyboard create, one request per invite dialog and QR", async ({
  page,
}) => {
  const h = await mockContract(page);
  await page.goto("/");
  await expect(
    page.getByRole("heading", { name: /分享文件/ }),
  ).toBeVisible();
  await page.getByRole("button", { name: "创建会话" }).focus();
  await page.keyboard.press("Enter");
  await expect(page.getByLabel("消息", { exact: true })).toBeEnabled();
  await page.getByRole("button", { name: "邀请", exact: true }).click();
  await expect(
    page.getByRole("textbox", { name: "邀请链接", exact: true }),
  ).toHaveValue(/#invite=secret-1/);
  await page.getByRole("tab", { name: "邀请二维码" }).click();
  await expect(page.getByAltText("邀请二维码")).toBeVisible();
  expect(h.invites).toBe(1);
  await page.getByRole("button", { name: "关闭邀请" }).click();
  await page.getByRole("button", { name: "邀请", exact: true }).click();
  await expect(
    page.getByRole("textbox", { name: "邀请链接", exact: true }),
  ).toHaveValue(/secret-2/);
  expect(h.invites).toBe(2);
});
test("invite copy works without Clipboard API and gives feedback inside the dialog", async ({
  page,
}) => {
  await page.addInitScript(() => {
    Object.defineProperty(navigator, "clipboard", { value: undefined });
  });
  await mockContract(page);
  await room(page);
  await page.getByRole("button", { name: "邀请", exact: true }).click();
  const dialog = page.getByRole("dialog", { name: "邀请加入会话" });
  const copy = dialog.getByRole("button", { name: "复制链接" });
  const link = dialog.getByRole("textbox", { name: "邀请链接" });
  await copy.click();
  await expect(dialog.getByRole("status")).toHaveText("邀请链接已复制");
  const expected = await link.inputValue();

  await page.evaluate(() => {
    document.execCommand = () => false;
  });
  await copy.click();
  await expect(dialog.getByRole("status")).toHaveText("复制失败，请手动复制");
  await expect(link).toBeFocused();
  expect(
    await link.evaluate((el: HTMLInputElement) =>
      el.value.slice(el.selectionStart ?? 0, el.selectionEnd ?? 0),
    ),
  ).toBe(expected);

  await dialog.getByRole("button", { name: "关闭邀请" }).click();
  const composer = page.getByLabel("消息", { exact: true });
  await composer.press("Control+v");
  await expect(composer).toHaveValue(expected);
});
test("contract UI: plain text, IME, length and clipboard failure", async ({
  page,
}) => {
  await mockContract(page);
  await room(page);
  const input = page.getByLabel("消息", { exact: true });
  await input.fill("<img onerror=alert(1)>");
  await input.dispatchEvent("keydown", { key: "Enter", isComposing: true });
  await expect(input).toHaveValue("<img onerror=alert(1)>");
  await input.press("Enter");
  await expect(page.locator(".bubble p")).toHaveText("<img onerror=alert(1)>");
  expect(await page.locator(".bubble img").count()).toBe(0);
  await page.evaluate(() =>
    Object.defineProperty(navigator, "clipboard", {
      configurable: true,
      value: { writeText: () => Promise.reject(new Error("denied")) },
    }),
  );
  await page.getByRole("button", { name: "复制", exact: true }).click();
  await expect(
    page.getByText("复制失败，请选中文字手动复制", { exact: true }),
  ).toBeVisible();
  await input.fill("😀".repeat(10001));
  await expect(
    page.getByRole("button", { name: "发送", exact: true }),
  ).toBeDisabled();
  await expect(page.locator(".counter")).toHaveText("10001 / 10000");
});
test("contract UI: drafts are local, Enter keeps files, errors retry manually", async ({
  page,
}) => {
  const h = await mockContract(page);
  await room(page);
  await page.getByLabel("选择附件文件").setInputFiles({
    name: "original.bin",
    mimeType: "application/octet-stream",
    buffer: Buffer.from("original"),
  });
  await expect(page.locator(".draft")).toHaveCount(1);
  expect(await page.locator(".attachment").count()).toBe(0);
  await page.getByLabel("消息", { exact: true }).fill("text-only");
  await page.getByLabel("消息", { exact: true }).press("Enter");
  await expect(page.locator(".draft")).toHaveCount(1);
  h.failUpload = true;
  await page.getByRole("button", { name: "发送", exact: true }).click();
  await expect(
    page.getByText("服务器磁盘空间不足", { exact: true }),
  ).toBeVisible();
  h.failUpload = false;
  await page.getByRole("button", { name: "重试", exact: true }).click();
  await expect(page.locator(".attachment")).toContainText("original.bin");
  await expect(page.locator(".draft")).toHaveCount(0);
});
test("contract UI: busy leaves attachments as drafts and still sends text", async ({
  page,
}) => {
  const h = await mockContract(page);
  await room(page);
  await page.getByLabel("选择附件文件").setInputFiles({
    name: "file.bin",
    mimeType: "application/octet-stream",
    buffer: Buffer.from("x"),
  });
  h.busy = true;
  await page.getByLabel("消息", { exact: true }).fill("文字照常发送");
  await page.getByRole("button", { name: "发送", exact: true }).click();
  await expect(page.locator(".bubble")).toContainText("文字照常发送");
  await expect(page.locator(".draft")).toContainText(
    "正在发送附件，请稍后再试",
  );
  expect(
    await page.getByRole("button", { name: "重试", exact: true }).count(),
  ).toBe(0);
});
test("contract UI: terminal ignores late events, valid invite reopens removed participation", async ({
  page,
}) => {
  const h = await mockContract(page);
  await room(page);
  h.remove();
  await expect(
    page.getByRole("heading", { name: "被移出会话", exact: true }),
  ).toBeVisible();
  h.snap();
  h.emit("message.created", { message: h.append("迟到消息") });
  await expect(page.getByLabel("消息", { exact: true })).toHaveCount(0);
  await page.evaluate(() => {
    history.pushState(null, "", "/r/room-12345678#invite=fresh");
    dispatchEvent(new PopStateEvent("popstate"));
  });
  await expect(page.getByLabel("消息", { exact: true })).toBeEnabled();
  await expect(page).toHaveURL(/\/r\/room-12345678$/);
});
test("contract UI: used invite preserves an existing member view", async ({
  page,
}) => {
  await mockContract(page);
  await room(page);
  await page.evaluate(() => {
    history.pushState(null, "", "/r/room-12345678#invite=used");
    dispatchEvent(new PopStateEvent("popstate"));
  });
  await expect(
    page.getByText("邀请已使用，请获取新链接", { exact: true }),
  ).toBeVisible();
  await expect(page.getByLabel("消息", { exact: true })).toBeEnabled();
});
test("contract UI: search jumps, empty state and safe highlights", async ({
  page,
}) => {
  const h = await mockContract(page);
  h.append("needle <b>纯文字</b>");
  await room(page);
  await page.getByRole("button", { name: "搜索", exact: true }).click();
  await page.getByRole("searchbox").fill("needle");
  await page.locator(".search-hit").click();
  await expect(page.locator(".message.highlight")).toContainText(
    "needle <b>纯文字</b>",
  );
  await page.getByRole("searchbox").fill("missing");
  await expect(
    page.getByText("没有找到匹配的消息", { exact: true }),
  ).toBeVisible();
});
test("contract UI: waiting, nomination, vote and owner visibility", async ({
  page,
}) => {
  const h = await mockContract(page);
  await room(page);
  h.snapshot.status = "electing";
  h.snapshot.owner_id = null;
  h.snapshot.election = {
    id: "e",
    phase: "waiting",
    round: 0,
    deadline: null,
    candidate_ids: [],
    eligible_voter_ids: [],
    completed_voter_ids: [],
    my_choice: null,
    my_voted: false,
  };
  h.snap();
  await expect(
    page.getByText("正在等待成员上线", { exact: true }),
  ).toBeVisible();
  await expect(
    page.getByRole("button", { name: "解散", exact: true }),
  ).toHaveCount(0);
  Object.assign(h.snapshot.election, {
    phase: "voting",
    round: 1,
    deadline: new Date(Date.now() + 300000).toISOString(),
    candidate_ids: ["other"],
    eligible_voter_ids: ["self"],
  });
  h.snap();
  await page.getByRole("radio", { name: "松鼠", exact: true }).check();
  await page.getByRole("button", { name: "投票", exact: true }).click();
  await expect(page.getByText("你已投票：松鼠", { exact: true })).toBeVisible();
});
test("contract UI: dissolve confirms irreversibility and stops composer", async ({
  page,
}) => {
  await mockContract(page);
  await room(page);
  await page.getByRole("button", { name: "解散", exact: true }).click();
  await expect(page.getByRole("dialog")).toContainText(
    "将立即删除所有消息和文件，所有成员退出，无法恢复。",
  );
  await page.getByRole("button", { name: "确认解散", exact: true }).click();
  await expect(
    page.getByRole("heading", { name: "会话已结束", exact: true }),
  ).toBeVisible();
  await expect(page.getByLabel("消息", { exact: true })).toHaveCount(0);
});
test("contract UI: mobile layout and screenshots", async ({ page }, info) => {
  await mockContract(page);
  await page.setViewportSize({ width: 1280, height: 900 });
  await page.goto("/");
  await expect(page.getByRole("button", { name: "创建会话" })).toBeEnabled();
  await page.screenshot({
    path: info.outputPath("home-desktop.png"),
    fullPage: true,
  });
  await page.getByRole("button", { name: "创建会话" }).click();
  await expect(page.getByLabel("消息", { exact: true })).toBeEnabled();
  await page.screenshot({
    path: info.outputPath("room-desktop.png"),
    fullPage: true,
  });
  await page.setViewportSize({ width: 375, height: 812 });
  await expect(
    page.getByRole("button", { name: "会话", exact: true }),
  ).toBeVisible();
  await expect
    .poll(() =>
      page.evaluate(() => document.documentElement.scrollWidth <= innerWidth),
    )
    .toBe(true);
  await page.screenshot({
    path: info.outputPath("room-mobile.png"),
    fullPage: true,
  });
  for (const width of [320, 375, 414]) {
    await page.setViewportSize({ width, height: 812 });
    await expect.poll(() => page.evaluate(() =>
      document.documentElement.scrollWidth <= innerWidth,
    )).toBe(true);
    await page.getByRole("button", { name: "邀请", exact: true }).click();
    await expect(page.getByRole("textbox", { name: "邀请链接", exact: true })).toBeVisible();
    await page.getByRole("tab", { name: "邀请二维码" }).click();
    await expect(page.getByAltText("邀请二维码")).toBeVisible();
    await expect.poll(() => page.getByRole("dialog", { name: "邀请加入会话" }).evaluate((el) =>
      el.scrollWidth <= el.clientWidth,
    )).toBe(true);
    if (width === 375) await page.screenshot({ path: info.outputPath("invite-mobile.png"), fullPage: true });
    await page.getByRole("button", { name: "关闭邀请" }).click();
  }
  await page.goto("/");
  for (const width of [320, 375, 414]) {
    await page.setViewportSize({ width, height: 812 });
    await expect(page.getByRole("button", { name: "创建会话" })).toBeEnabled();
    await expect.poll(() => page.evaluate(() =>
      document.documentElement.scrollWidth <= innerWidth,
    )).toBe(true);
    if (width === 375) await page.screenshot({ path: info.outputPath("home-mobile.png"), fullPage: true });
  }
});
test("contract UI: grace-period transfer refusal refreshes authoritative snapshot", async ({
  page,
}) => {
  const h = await mockContract(page);
  await room(page);
  await page.getByRole("button", { name: "成员", exact: true }).click();
  await page.getByRole("button", { name: "转移所有权", exact: true }).click();
  await page
    .getByRole("dialog", { name: "转移所有权", exact: true })
    .getByRole("button", { name: "确认", exact: true })
    .click();
  await expect(
    page.getByText("对方已离线，无法转移", { exact: true }),
  ).toBeVisible();
  expect(
    h.commands.filter((c) => c.type === "room.resume").length,
  ).toBeGreaterThanOrEqual(2);
  await expect(
    page.getByRole("button", { name: "解散", exact: true }),
  ).toBeVisible();
});
test("contract UI: election result remains visible after active snapshot", async ({
  page,
}) => {
  const h = await mockContract(page);
  await room(page);
  h.emit("election.result", {
    election_id: "e",
    round: 1,
    outcome: "elected",
    winner_id: "self",
    tally: [{ candidate_id: "self", votes: 2 }],
  });
  h.snap();
  await expect(
    page.getByRole("region", { name: "竞选结果", exact: true }),
  ).toContainText("云杉 2票");
  await page.getByRole("button", { name: "关闭竞选结果", exact: true }).click();
  await expect(
    page.getByRole("region", { name: "竞选结果", exact: true }),
  ).toHaveCount(0);
});
test("contract UI: keyboard vote and stale search response isolation", async ({
  page,
}) => {
  const h = await mockContract(page);
  await room(page);
  h.snapshot.status = "electing";
  h.snapshot.owner_id = null;
  h.snapshot.election = {
    id: "keyboard-election",
    phase: "voting",
    round: 1,
    deadline: new Date(Date.now() + 300000).toISOString(),
    candidate_ids: ["other"],
    eligible_voter_ids: ["self"],
    completed_voter_ids: [],
    my_voted: false,
    my_choice: null,
  };
  h.snap();
  await page.getByRole("radio", { name: "松鼠", exact: true }).press("Space");
  await page.getByRole("button", { name: "投票", exact: true }).press("Enter");
  await expect(page.getByText("你已投票：松鼠", { exact: true })).toBeVisible();
  let release!: () => void;
  const held = new Promise<void>((resolve) => (release = resolve));
  let oldStarted!: () => void;
  const started = new Promise<void>((resolve) => (oldStarted = resolve));
  await page.route("**/search?**", async (route) => {
    const q = new URL(route.request().url()).searchParams.get("q");
    if (q === "old") {
      oldStarted();
      await held;
    }
    await route
      .fulfill({ json: { code: 0, message: "success", data: { hits: [], next_cursor: null } } })
      .catch(() => {});
  });
  await page.getByRole("button", { name: "搜索", exact: true }).click();
  await page.getByRole("searchbox").fill("old");
  await started;
  await page.getByRole("searchbox").fill("new");
  await expect(
    page.getByText("没有找到匹配的消息", { exact: true }),
  ).toBeVisible();
  release();
  await expect(page.getByRole("searchbox")).toHaveValue("new");
});
test("contract UI: unknown or malformed paths return to home", async ({
  page,
}) => {
  await mockContract(page);
  for (const path of ["/unknown", "/r/a/b", "/r/%E0%A4%A"]) {
    await page.goto("/");
    await page.evaluate((path) => {
      history.pushState(null, "", path);
      dispatchEvent(new PopStateEvent("popstate"));
    }, path);
    await expect(page).toHaveURL(/\/$/);
    await expect(page.getByRole("button", { name: "创建会话" })).toBeEnabled();
  }
});

test("contract UI: history follows current nicknames", async ({ page }) => {
 const h = await mockContract(page);
 await room(page);
 await page.getByLabel("消息", { exact: true }).fill("改名前的消息");
 await page.getByLabel("消息", { exact: true }).press("Enter");
 await expect(page.locator(".message-meta strong")).toHaveText("云杉");
 await page.getByRole("link", { name: "File Fire" }).click();
 await page.getByRole("button", { name: "修改昵称" }).click();
 await page.getByRole("textbox", { name: "昵称", exact: true }).fill("新的昵称");
 await page.getByRole("button", { name: "保存", exact: true }).click();
 await page.locator(".room-link").first().click();
 await expect(page.locator(".message-meta strong")).toHaveText("新的昵称");
 const peer = h.append("其他人的旧消息");
 peer.sender = { user_id: "other", nickname: "旧昵称" };
 h.emit("message.created", { message: peer });
 h.snapshot.members[1].nickname = "新的成员昵称";
 h.snap();
 await expect(page.locator(".message-meta strong").last()).toHaveText("新的成员昵称");
});

test("contract UI: image opens a responsive preview and returns focus", async ({ page }) => {
 const h = await mockContract(page);
 await room(page);
 const png = "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+aXioAAAAASUVORK5CYII=";
 const image = h.append("");
 image.kind = "image";
 image.attachment = { id: "preview-image", name: "示例.png", size_bytes: 68, media_type: "image/png", previewable: true, preview_path: png, download_path: png };
 h.emit("message.created", { message: image });
 const trigger = page.getByRole("button", { name: "放大查看图片：示例.png" });
 const dialog = page.getByRole("dialog", { name: "示例.png", exact: true });
 await trigger.click();
 await expect(dialog).toBeVisible();
 await expect(page.getByAltText("大图：示例.png")).toBeVisible();
 await page.keyboard.press("Escape");
 await expect(dialog).not.toBeVisible();
 await expect(trigger).toBeFocused();
 await page.setViewportSize({ width: 375, height: 812 });
 await trigger.click();
 await expect.poll(() => dialog.evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true);
 await page.getByRole("button", { name: "关闭大图" }).click();
 await expect(dialog).not.toBeVisible();
 await trigger.click();
 await page.mouse.click(2, 2);
 await expect(dialog).not.toBeVisible();
});

test("contract UI: LAN HTTP without randomUUID supports commands and attachments", async ({ page }) => {
 await page.addInitScript(() => {
  Object.defineProperty(Crypto.prototype, "randomUUID", { value: undefined, configurable: true });
 });
 const h = await mockContract(page);
 await room(page);
 await page.getByLabel("消息", { exact: true }).fill("手机 HTTP 文字");
 await page.getByLabel("消息", { exact: true }).press("Enter");
 await expect(page.locator(".bubble p")).toHaveText("手机 HTTP 文字");
 await page.getByLabel("选择附件文件").setInputFiles({ name: "mobile.txt", mimeType: "text/plain", buffer: Buffer.from("mobile") });
 await expect(page.locator(".draft")).toHaveCount(1);
 h.failUpload = true;
 await page.getByRole("button", { name: "发送", exact: true }).click();
 await expect(page.getByText("服务器磁盘空间不足", { exact: true })).toBeVisible();
 h.failUpload = false;
 await page.getByRole("button", { name: "重试", exact: true }).click();
 await expect(page.locator(".attachment")).toContainText("mobile.txt");
 await page.reload();
 await expect(page.getByLabel("消息", { exact: true })).toBeEnabled();
 const ids = h.commands.map(command => command.request_id);
 expect(ids.length).toBeGreaterThan(3);
 expect(new Set(ids).size).toBe(ids.length);
});
test("contract UI: owner names the room, id stays visible", async ({
  page,
}) => {
  await mockContract(page);
  await room(page);
  await expect(page.locator(".room-heading h1")).toHaveText("#room-123");
  await page.getByRole("button", { name: "重命名会话" }).click();
  const input = page.getByLabel("会话名称");
  await input.fill("设计稿交接");
  await input.press("Enter");
  await expect(page.locator(".room-heading h1")).toHaveText("设计稿交接");
  await expect(page.locator(".room-id")).toHaveText("#room-123");
  await expect(page.locator(".room-link").first()).toContainText("设计稿交接");
  await expect(page.locator(".room-link").first()).toContainText("#room-123");
  await page.getByRole("button", { name: "重命名会话" }).click();
  await page.getByLabel("会话名称").press("Escape");
  await expect(page.locator(".room-heading h1")).toHaveText("设计稿交接");
});
