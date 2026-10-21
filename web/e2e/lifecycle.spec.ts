import { closeIdentities } from "./helpers";
import { test, expect, type Page } from "@playwright/test";
import { execSync, execFileSync } from "node:child_process";
import { newIdentity, createRoom, joinByLink, sendText } from "./helpers";
function fixture(roomId: string, mode: "expired_empty" | "expired_ban") {
  const output = execFileSync(
    "go",
    [
      "test",
      "./internal/service",
      "-run",
      "^TestE2EFixture$",
      "-count=1",
      "-v",
    ],
    {
      cwd: "..",
      env: {
        ...process.env,
        FILE_FIRE_E2E_ROOM_ID: roomId,
        FILE_FIRE_E2E_MODE: mode,
      },
      timeout: 45000,
      encoding: "utf8",
    },
  );
  if (!output.includes("--- PASS: TestE2EFixture"))
    throw new Error(`Fixture helper did not execute successfully: ${output}`);
}
function lifecycle(command: string) {
  const value = process.env[command];
  if (!value)
    throw new Error(
      `${command} is required for isolated real-backend lifecycle tests`,
    );
  execSync(value, { stdio: "pipe", timeout: 45000 });
}
async function healthy(page: Page) {
  await expect
    .poll(
      async () => {
        try {
          return (await (await page.request.get("/healthz")).json()).code;
        } catch {
          return -1;
        }
      },
      { timeout: 45000 },
    )
    .toBe(0);
}
test("restart retains membership and original messages without invitation", async ({
  browser,
}) => {
  test.setTimeout(180000);
  const a = await newIdentity(browser);
  const rooms = [];
  for (let n = 0; n < 10; n++) {
    if (n) await a.page.goto("/");
    const room = await createRoom(a.page);
    await sendText(a.page, `restart-message-${n}`);
    rooms.push(room.roomId);
  }
  lifecycle("E2E_RESTART_CMD");
  await healthy(a.page);
  const peer = await a.context.newPage();
  await peer.goto(`/r/${rooms.at(-1)}`);
  await expect(peer.getByLabel("消息", {exact:true})).toBeEnabled();
  await sendText(peer, "重启后验证原页面自动恢复订阅");
  await expect(a.page.getByText("重启后验证原页面自动恢复订阅", {exact:true})).toBeVisible({timeout:45000});
  await peer.close();
  await a.page.goto("/");
  for (const [n, id] of rooms.entries()) {
    await a.page.goto(`/r/${id}`);
    await expect(
      a.page.getByText(`restart-message-${n}`, { exact: true }),
    ).toBeVisible({ timeout: 45000 });
    expect(a.page.url()).not.toContain("invite");
  }
});
test("empty room can be re-entered before retention expiry", async ({
  browser,
}) => {
  const a = await newIdentity(browser);
  const room = await createRoom(a.page);
  await sendText(a.page, "保留历史");
  await a.page.close();
  const page = await a.context.newPage();
  await page.goto("/");
  await page
    .getByRole("link")
    .filter({ hasText: room.roomId.slice(0, 8) })
    .click();
  await expect(page.getByText("保留历史", { exact: true })).toBeVisible();
});
test("stopped-server expired retention rejects old invite", async ({
  browser,
}) => {
  test.setTimeout(180000);
  if (!process.env.FILE_FIRE_E2E_CONFIG)
    throw new Error(
      "FILE_FIRE_E2E_CONFIG and isolated .e2e-fixture data directory required",
    );
  const a = await newIdentity(browser),
    b = await newIdentity(browser);
  const room = await createRoom(a.page);
  await a.page.close();
  await new Promise((resolve) => setTimeout(resolve, 3000));
  lifecycle("E2E_STOP_CMD");
  try {
    fixture(room.roomId, "expired_empty");
  } finally {
    lifecycle("E2E_START_CMD");
  }
  await healthy(b.page);
  await b.page.goto(room.inviteUrl);
  await expect(
    b.page.getByRole("heading", { name: "会话已结束", exact: true }),
  ).toBeVisible();
});
test("expired ban permits same-page independent invitation rejoin", async ({
  browser,
}) => {
  test.setTimeout(180000);
  const a = await newIdentity(browser),
    b = await newIdentity(browser);
  const room = await createRoom(a.page);
  await sendText(a.page, "重新加入前的历史");
  await joinByLink(b.page, room.inviteUrl);
  await a.page.getByRole("button", { name: "邀请", exact: true }).click();
  await expect(
    a.page.getByRole("textbox", { name: "邀请链接", exact: true }),
  ).toHaveValue(/#invite=/);
  const fresh = await a.page
    .getByRole("textbox", { name: "邀请链接", exact: true })
    .inputValue();
  await a.page.getByRole("button", { name: "关闭邀请" }).click();
  await a.page.getByRole("button", { name: "成员", exact: true }).click();
  await a.page.getByRole("button", { name: "踢出", exact: true }).click();
  await a.page
    .getByRole("dialog")
    .getByRole("button", { name: "确认", exact: true })
    .click();
  await expect(
    b.page.getByRole("heading", { name: "被移出会话", exact: true }),
  ).toBeVisible();
  lifecycle("E2E_STOP_CMD");
  try {
    fixture(room.roomId, "expired_ban");
  } finally {
    lifecycle("E2E_START_CMD");
  }
  await healthy(b.page);
  await expect(
    b.page.getByText("连接已中断，正在重连…", { exact: true }),
  ).toHaveCount(0, { timeout: 45000 });
  await b.page.evaluate((url) => {
    history.pushState(null, "", url);
    dispatchEvent(new PopStateEvent("popstate"));
  }, fresh);
  await expect(b.page.getByLabel("消息", { exact: true })).toBeEnabled();
  await expect(
    b.page.getByText("重新加入前的历史", { exact: true }),
  ).toBeVisible();
  await expect(b.page).toHaveURL(new RegExp(`/r/${room.roomId}$`));
});
test("oversized native file is rejected before upload while text still sends", async ({
  browser,
}) => {
  const { mkdtemp, writeFile, truncate, rm } = await import("node:fs/promises");
  const { tmpdir } = await import("node:os");
  const { join } = await import("node:path");
  const dir = await mkdtemp(join(tmpdir(), "file-fire-limit-")),
    path = join(dir, "oversized.bin");
  try {
    await writeFile(path, "");
    await truncate(path, 1_000_000_001);
    const a = await newIdentity(browser);
    await createRoom(a.page);
    let uploads = 0;
    a.page.on("request", (r) => {
      if (r.method() === "POST" && r.url().endsWith("/upload")) uploads++;
    });
    await a.page.getByLabel("选择附件文件").setInputFiles(path);
    await expect(a.page.locator(".draft")).toContainText("超过单文件上限");
    await expect(a.page.locator(".composer-foot")).toContainText(
      "单个文件上限 1 GB",
    );
    await expect(
      a.page.getByRole("button", { name: "发送 ↑", exact: true }),
    ).toBeDisabled();
    await sendText(a.page, "超限附件不阻塞文字");
    await expect(a.page.locator(".bubble p")).toHaveText("超限附件不阻塞文字");
    expect(uploads).toBe(0);
  } finally {
    await rm(dir, { recursive: true, force: true });
  }
});
test("dissolve invalidates content URLs and removes database rows and original files", async ({
  browser,
}) => {
  const data = process.env.E2E_DATA_DIR;
  if (!data)
    throw new Error(
      "E2E_DATA_DIR must name the isolated marked test data directory",
    );
  const { access } = await import("node:fs/promises"),
    { join } = await import("node:path"),
    { DatabaseSync } = await import("node:sqlite");
  await access(join(data, ".e2e-fixture"));
  const a = await newIdentity(browser);
  const room = await createRoom(a.page);
  await sendText(a.page, "清理校验文字");
  await a.page.getByLabel("选择附件文件").setInputFiles({
    name: "delete-original.bin",
    mimeType: "application/octet-stream",
    buffer: Buffer.from("to be deleted"),
  });
  await a.page.getByRole("button", { name: "发送 ↑", exact: true }).click();
  const link = a.page.getByRole("link", { name: "下载", exact: true });
  await expect(link).toBeVisible();
  const download = (await link.getAttribute("href"))!;
  const attachmentId = download.split("/attachment/")[1].split("/")[0];
  await access(join(data, "rooms", room.roomId, attachmentId));
  await a.page.getByRole("button", { name: "解散", exact: true }).click();
  await a.page
    .getByRole("dialog")
    .getByRole("button", { name: "确认解散", exact: true })
    .click();
  await expect(
    a.page.getByRole("heading", { name: "会话已结束", exact: true }),
  ).toBeVisible();
  for (const path of [
    download,
    `/api/room/${room.roomId}/message?before_seq=100&limit=50`,
    `/api/room/${room.roomId}/search?q=清理`,
  ]) {
    const response = await a.context.request.get(path, {
      headers: { Origin: process.env.E2E_BASE_URL || "http://localhost:8080" },
    });
    expect((await response.json()).code).not.toBe(0);
  }
  await expect
    .poll(async () => {
      try {
        await access(join(data, "rooms", room.roomId, attachmentId));
        return false;
      } catch {
        return true;
      }
    })
    .toBe(true);
  const db = new DatabaseSync(join(data, "store.sqlite"), { readOnly: true });
  try {
    for (const table of [
      "messages",
      "attachments",
      "bans",
      "members",
      "invitations",
      "elections",
    ]) {
      await expect
        .poll(() =>
          Number(
            db
              .prepare(`SELECT COUNT(*) AS n FROM ${table} WHERE room_id = ?`)
              .get(room.roomId)?.n,
          ),
        )
        .toBe(0);
    }
    await expect
      .poll(() =>
        Number(
          db
            .prepare("SELECT COUNT(*) AS n FROM rooms WHERE id = ?")
            .get(room.roomId)?.n,
        ),
      )
      .toBe(0);
  } finally {
    db.close();
  }
});

test.afterEach(closeIdentities);
