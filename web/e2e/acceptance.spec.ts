import { closeIdentities } from "./helpers";
import { test, expect, type Browser, type Page } from "@playwright/test";
import { performance } from "node:perf_hooks";
import os from "node:os";
import { readFileSync } from "node:fs";
import { createHash } from "node:crypto";
import { execFileSync, execSync } from "node:child_process";
import {
  newIdentity,
  blankIdentity,
  createRoom,
  invite,
  joinByLink,
  seedMessages,
  sendText,
  confirm,
} from "./helpers";
interface Sample {
  name: string;
  elapsed_ms?: number;
  limit_ms?: number;
  put_attempts?: number;
  duplicates?: number;
  error?: string;
}
async function record(samples: Sample[], browser: Browser) {
  await test.info().attach("fixed-protocol-samples", {
    body: JSON.stringify(
      {
        host: {
          cpu: os.cpus()[0]?.model,
          cores: os.cpus().length,
          memory: os.totalmem(),
          os: `${os.platform()} ${os.release()}`,
          node: process.version,
        },
        base_url: process.env.E2E_BASE_URL || "http://localhost:8080",
        browser: browser.version(),
        go: execFileSync("go", ["version"], { encoding: "utf8" }).trim(),
        binary_sha256: process.env.E2E_BINARY
          ? createHash("sha256")
              .update(readFileSync(process.env.E2E_BINARY))
              .digest("hex")
          : null,
        config: process.env.FILE_FIRE_E2E_CONFIG
          ? readFileSync(process.env.FILE_FIRE_E2E_CONFIG, "utf8")
          : null,
        network: "same-host localhost; no injected delay except SC-004/005",
        samples,
      },
      null,
      2,
    ),
    contentType: "application/json",
  });
}
async function measure(
  samples: Sample[],
  name: string,
  limit: number,
  action: () => Promise<void>,
  condition: () => Promise<void>,
) {
  const start = performance.now();
  try {
    await action();
    await condition();
    const elapsed_ms = performance.now() - start;
    samples.push({ name, elapsed_ms, limit_ms: limit });
    expect(elapsed_ms, name).toBeLessThanOrEqual(limit);
  } catch (e) {
    samples.push({ name, error: String(e) });
    throw e;
  }
}
async function fourPages(browser: Browser) {
  const a = await newIdentity(browser),
    b = await newIdentity(browser);
  const room = await createRoom(a.page);
  await joinByLink(b.page, room.inviteUrl);
  const a2 = await a.context.newPage(),
    b2 = await b.context.newPage();
  for (const p of [a2, b2]) {
    await p.goto(`/r/${room.roomId}`);
    await expect(p.getByLabel("消息", { exact: true })).toBeEnabled();
  }
  return { a, b, room, pages: [a.page, a2, b.page, b2] };
}
for (const round of [1, 2, 3])
  test.describe(`fixed acceptance round ${round}`, () => {
    test("SC-001 fresh navigation to real clipboard in three clicks", async ({
      browser,
    }) => {
      const samples: Sample[] = [];
      try {
        for (let n = 0; n < 5; n++) {
          const a = await blankIdentity(browser);
          let clicks = 0;
          await measure(
            samples,
            `SC-001-${n}`,
            30000,
            async () => {
              await a.page.goto("/");
              await a.page.getByRole("button", { name: "创建会话" }).click();
              clicks++;
              await a.page
                .getByRole("button", { name: "邀请", exact: true })
                .click();
              clicks++;
              await a.page
                .getByRole("button", { name: "复制链接", exact: true })
                .click();
              clicks++;
            },
            async () => {
              await expect
                .poll(() =>
                  a.page.evaluate(() => navigator.clipboard.readText()),
                )
                .toContain("#invite=");
            },
          );
          expect(clicks).toBeLessThanOrEqual(3);
          await a.context.close();
        }
      } finally {
        await record(samples, browser);
      }
    });
    test("SC-002 ten independent invitations restore actual history", async ({
      browser,
    }) => {
      test.setTimeout(180000);
      const samples: Sample[] = [];
      const a = await newIdentity(browser),
        room = await createRoom(a.page);
      await seedMessages(
        a.page,
        room.roomId,
        Array.from({ length: 100 }, (_, i) => `join-history-${i}`),
      );
      try {
        for (let n = 0; n < 10; n++) {
          const next = await invite(a.page);
          await next.dialog.getByRole("button", { name: "关闭邀请" }).click();
          const b = await blankIdentity(browser);
          await measure(
            samples,
            `SC-002-${n}`,
            5000,
            async () => {
              await b.page.goto(next.url);
            },
            async () => {
              await expect(
                b.page.getByText("join-history-99", { exact: true }),
              ).toBeVisible();
              await expect(
                b.page.getByLabel("消息", { exact: true }),
              ).toBeEnabled();
            },
          );
          await b.context.close();
        }
      } finally {
        await record(samples, browser);
      }
    });
    test("SC-003 four pages and three hundred receiving samples", async ({
      browser,
    }) => {
      test.setTimeout(180000);
      const samples: Sample[] = [];
      const { pages } = await fourPages(browser);
      await new Promise((resolve) => setTimeout(resolve, 5000));
      try {
        for (let n = 0; n < 100; n++) {
          const scheduled = performance.now(),
            sender = n % 2 === 0 ? pages[0] : pages[2],
            text = `r${round}-${String(n).padStart(3, "0")}-`.padEnd(100, "文");
          const start = performance.now();
          await sendText(sender, text);
          await Promise.all(
            pages
              .filter((p) => p !== sender)
              .map(async (p, i) => {
                await expect(
                  p.locator(".bubble p").filter({ hasText: text }),
                ).toHaveCount(1);
                const elapsed_ms = performance.now() - start;
                samples.push({
                  name: `SC-003-${n}-${i}`,
                  elapsed_ms,
                  limit_ms: 1000,
                });
                expect(elapsed_ms).toBeLessThanOrEqual(1000);
              }),
          );
          const delay = 500 - (performance.now() - scheduled);
          if (delay > 0)
            await new Promise((resolve) => setTimeout(resolve, delay));
        }
        await new Promise((resolve) => setTimeout(resolve, 10000));
        for (const page of pages) {
          expect(
            await page
              .locator(".bubble p")
              .filter({ hasText: `r${round}-` })
              .count(),
          ).toBe(100);
        }
      } finally {
        await record(samples, browser);
      }
    });
    test("SC-004 real PUT held thirty seconds while thirty receiving samples arrive", async ({
      browser,
    }) => {
      test.setTimeout(120000);
      const samples: Sample[] = [];
      const { a, pages } = await fourPages(browser);
      let release!: () => void, started!: () => void;
      const held = new Promise<void>((resolve) => (release = resolve)),
        putStarted = new Promise<void>((resolve) => (started = resolve));
      await a.page.route("**/upload/*/items/*", async (route) => {
        started();
        await held;
        await route.continue().catch(() => {});
      });
      try {
        await a.page.getByLabel("选择附件文件").setInputFiles({
          name: "slow-fixed.bin",
          mimeType: "application/octet-stream",
          buffer: Buffer.from("slow"),
        });
        await a.page
          .getByRole("button", { name: "发送 ↑", exact: true })
          .click();
        await putStarted;
        const start = performance.now();
        await expect(
          pages[1].getByRole("button", { name: "＋ 选择文件", exact: true }),
        ).toBeDisabled();
        for (let n = 0; n < 10; n++) {
          await new Promise((resolve) =>
            setTimeout(
              resolve,
              Math.max(0, start + (n + 1) * 1000 - performance.now()),
            ),
          );
          const text = `slow-${round}-${n}`.padEnd(100, "文");
          await sendText(a.page, text);
          await Promise.all(
            pages.slice(1).map(async (p, i) => {
              await expect(p.getByText(text, { exact: true })).toBeVisible();
              samples.push({
                name: `SC-004-${n}-${i}`,
                elapsed_ms: performance.now() - start,
              });
            }),
          );
          expect(await pages[2].locator(".attachment").count()).toBe(0);
        }
        await new Promise((resolve) =>
          setTimeout(resolve, Math.max(0, 30000 - (performance.now() - start))),
        );
      } finally {
        release();
        await record(samples, browser);
      }
      await expect(
        pages[2].locator(".attachment").filter({ hasText: "slow-fixed.bin" }),
      ).toHaveCount(1);
    });
    test("SC-005 ten transient and ten exhausted batches", async ({
      browser,
    }) => {
      test.setTimeout(180000);
      const samples: Sample[] = [];
      try {
        for (const permanent of [false, true]) {
          const results = await Promise.allSettled(
            Array.from({ length: 10 }, async (_, n) => {
              const a = await newIdentity(browser);
              await createRoom(a.page);
              let attempts = 0;
              await a.page.route("**/upload/*/items/*", (route) => {
                attempts++;
                return permanent || attempts === 1
                  ? route.abort()
                  : route.continue();
              });
              const name = `fault-${round}-${permanent}-${n}.bin`,
                start = performance.now();
              try {
                await a.page.getByLabel("选择附件文件").setInputFiles({
                  name,
                  mimeType: "application/octet-stream",
                  buffer: Buffer.from("fault"),
                });
                await a.page
                  .getByRole("button", { name: "发送 ↑", exact: true })
                  .click();
                if (permanent) {
                  await expect(
                    a.page.getByRole("button", { name: "重试", exact: true }),
                  ).toBeVisible({ timeout: 60000 });
                  expect(attempts).toBe(4);
                  expect(
                    await a.page
                      .locator(".attachment")
                      .filter({ hasText: name })
                      .count(),
                  ).toBe(0);
                } else {
                  await expect(
                    a.page.locator(".attachment").filter({ hasText: name }),
                  ).toHaveCount(1, { timeout: 60000 });
                  expect(attempts).toBeLessThanOrEqual(4);
                }
                const elapsed_ms = performance.now() - start;
                expect(elapsed_ms).toBeLessThanOrEqual(60000);
                samples.push({
                  name,
                  elapsed_ms,
                  put_attempts: attempts,
                  duplicates: 0,
                });
              } catch (error) {
                samples.push({
                  name,
                  put_attempts: attempts,
                  error: String(error),
                });
                throw error;
              } finally {
                await a.context.close();
              }
            }),
          );
          for (const result of results)
            if (result.status === "rejected") throw result.reason;
        }
      } finally {
        await record(samples, browser);
      }
    });
    test("SC-006 ten rooms restore on close/reopen and restart", async ({
      browser,
    }) => {
      test.setTimeout(180000);
      const samples: Sample[] = [];
      const a = await newIdentity(browser),
        ids: string[] = [];
      for (let n = 0; n < 10; n++) {
        if (n) await a.page.goto("/");
        ids.push((await createRoom(a.page)).roomId);
        await sendText(a.page, `retained-${round}-${n}`);
      }
      let page = a.page;
      try {
        for (const restart of [false, true]) {
          await page.close();
          if (restart) {
            const command = process.env.E2E_RESTART_CMD;
            if (!command) throw new Error("E2E_RESTART_CMD is required");
            execSync(command, { timeout: 45000, stdio: "pipe" });
            await expect
              .poll(
                async () => {
                  try {
                    return (await (await a.context.request.get("/healthz")).json()).code;
                  } catch {
                    return -1;
                  }
                },
                { timeout: 45000 },
              )
              .toBe(0);
          }
          const start = performance.now();
          page = await a.context.newPage();
          for (const [n, id] of ids.entries()) {
            await page.goto("/");
            await page
              .getByRole("link")
              .filter({ hasText: id.slice(0, 8) })
              .click();
            await expect(
              page.getByText(`retained-${round}-${n}`, { exact: true }),
            ).toBeVisible({ timeout: 45000 });
            const elapsed_ms = performance.now() - start;
            samples.push({
              name: `SC-006-${restart}-${n}`,
              elapsed_ms,
              limit_ms: 45000,
            });
            expect(elapsed_ms).toBeLessThanOrEqual(45000);
            expect(page.url()).not.toContain("invite");
          }
        }
      } finally {
        await record(samples, browser);
      }
    });
    test("SC-007 one hundred unloaded text and attachment targets", async ({
      browser,
    }) => {
      test.setTimeout(600000);
      const samples: Sample[] = [];
      const a = await newIdentity(browser),
        room = await createRoom(a.page);
      const textTargets = Array.from(
          { length: 50 },
          (_, n) => `target-text-${String(n).padStart(3, "0")}-unique`,
        ),
        fileTargets = Array.from(
          { length: 50 },
          (_, n) => `target-file-${n}.bin`,
        );
      await seedMessages(a.page, room.roomId, textTargets);
      await a.page.getByLabel("选择附件文件").setInputFiles(
        fileTargets.map((name) => ({
          name,
          mimeType: "application/octet-stream",
          buffer: Buffer.from(name),
        })),
      );
      await a.page.getByRole("button", { name: "发送 ↑", exact: true }).click();
      await expect(a.page.locator(".draft")).toHaveCount(0, {
        timeout: 120000,
      });
      const result = await a.page.request.get(
        `/api/room/${room.roomId}/message?before_seq=9007199254740991&limit=1`,
      );
      const current = (await result.json()).messages.at(-1)?.seq ?? 0;
      await seedMessages(
        a.page,
        room.roomId,
        Array.from(
          { length: Math.max(0, 1000 - current) },
          (_, n) => `filler-${n}`,
        ),
      );
      try {
        for (const target of [...textTargets, ...fileTargets]) {
          await a.page.reload();
          await expect(
            a.page.getByLabel("消息", { exact: true }),
          ).toBeEnabled();
          await a.page
            .getByRole("button", { name: "搜索", exact: true })
            .click();
          await a.page.getByRole("searchbox").fill(target);
          const hit = a.page
            .locator(".search-hit")
            .filter({ hasText: target })
            .first();
          await expect(hit).toBeVisible();
          await measure(
            samples,
            `SC-007-${target}`,
            2000,
            () => hit.click(),
            async () => {
              await expect(a.page.locator(".message.highlight")).toContainText(
                target,
              );
            },
          );
        }
      } finally {
        await record(samples, browser);
      }
    });
    test("SC-008 ten kicks and ten dissolves terminate all affected pages", async ({
      browser,
    }) => {
      test.setTimeout(600000);
      const samples: Sample[] = [];
      const observations: {
        at: number;
        count: () => number;
        stopped: number;
        a: import("@playwright/test").BrowserContext;
        b: import("@playwright/test").BrowserContext;
      }[] = [];
      try {
        for (const dissolve of [false, true])
          for (let n = 0; n < 10; n++) {
            const { a, b, pages } = await fourPages(browser);
            let attempts = 0;
            await b.context.route("**/upload/*/items/*", (route) => {
              attempts++;
              return route.abort();
            });
            await b.page.getByLabel("选择附件文件").setInputFiles({
              name: "terminal.bin",
              mimeType: "application/octet-stream",
              buffer: Buffer.from("terminal"),
            });
            await b.page
              .getByRole("button", { name: "发送 ↑", exact: true })
              .click();
            await expect.poll(() => attempts).toBeGreaterThan(0);
            if (dissolve) {
              await a.page
                .getByRole("button", { name: "解散", exact: true })
                .click();
            } else {
              await a.page
                .getByRole("button", { name: "成员", exact: true })
                .click();
              await a.page
                .getByRole("button", { name: "踢出", exact: true })
                .click();
            }
            const start = performance.now();
            await confirm(a.page, dissolve ? "确认解散" : "确认");
            await Promise.all(
              (dissolve ? pages : pages.slice(2)).map(async (p, i) => {
                await expect(
                  p.getByRole("heading", {
                    name: dissolve ? "会话已结束" : "被移出会话",
                    exact: true,
                  }),
                ).toBeVisible();
                await expect(p.getByLabel("消息", { exact: true })).toHaveCount(
                  0,
                );
                const elapsed_ms = performance.now() - start;
                samples.push({
                  name: `SC-008-${dissolve}-${n}-${i}`,
                  elapsed_ms,
                  limit_ms: 2000,
                });
                expect(elapsed_ms).toBeLessThanOrEqual(2000);
              }),
            );
            const stopped = attempts;
            observations.push({
              at: performance.now(),
              count: () => attempts,
              stopped,
              a: a.context,
              b: b.context,
            });
          }
        for (const observation of observations) {
          await new Promise((resolve) =>
            setTimeout(
              resolve,
              Math.max(0, 10000 - (performance.now() - observation.at)),
            ),
          );
          expect(observation.count()).toBe(observation.stopped);
          await observation.a.close();
          await observation.b.close();
        }
      } finally {
        await record(samples, browser);
      }
    });
  });

test.afterEach(closeIdentities);
