import { test, expect } from "@playwright/test";
test("tagged binary serves real SPA and immutable assets without swallowing API errors", async ({
  request,
}) => {
  const index = await request.get("/");
  expect(index.status()).toBe(200);
  expect(index.headers()["cache-control"]).toContain("no-cache");
  const html = await index.text();
  expect(html).toContain('<div id="root"></div>');
  const asset = /src="(\/assets\/[^\"]+\.js)"/.exec(html)?.[1];
  expect(asset).toBeTruthy();
  const js = await request.get(asset!);
  expect(js.status()).toBe(200);
  expect(js.headers()["cache-control"]).toContain("immutable");
  const direct = await request.get("/r/direct-link");
  expect(direct.status()).toBe(200);
  expect(await direct.text()).toBe(html);
  for (const path of ["/api", "/api/unknown", "/ws"]) {
    const response = await request.get(path);
    expect(response.status()).toBeGreaterThanOrEqual(400);
    expect(response.headers()["content-type"] || "").not.toContain("text/html");
    expect(await response.text()).not.toContain('<div id="root">');
  }
});
