import { randomUUID } from "node:crypto";
import { test, expect } from "@playwright/test";
import { loadConfig } from "../../scripts/development/config.mjs";
import { login } from "./navigation.mjs";

async function createTask(page, title) {
  const config = await loadConfig();
  await login(page, config);
  const post = async (path, data) => {
    const response = await page.request.post("/api/v1" + path, { data });
    expect(response.ok(), await response.text()).toBeTruthy();
    return response.json();
  };
  const project = await post("/projects", {
    name: "执行轨迹 " + randomUUID().slice(0, 8),
  });
  const base = "/projects/" + project.id;
  const task = await post(base + "/tasks", { title });
  const address = base + "/tasks/" + task.id;
  const detail = async () => {
    const response = await page.request.get("/api/v1" + address);
    expect(response.ok()).toBeTruthy();
    return response.json();
  };
  return { post, base, address, detail };
}

test("翻页后轮询补齐活动，切换页签保留历史记录", async ({ page }) => {
  test.setTimeout(60000);
  const { post, address } = await createTask(page, "记录连续检查结果");
  const record = (n) =>
    post(address + "/activity", { summary: "检查记录 " + n });
  for (let n = 1; n <= 50; n++) await record(n);
  await page.goto(address);
  const older = page.getByRole("button", { name: "查看更早的活动" });
  const rows = page.getByRole("tabpanel").getByRole("listitem");
  await expect(rows).toHaveCount(50);
  await older.click();
  await expect(rows).toHaveCount(51);
  await record(51);
  await expect(rows.first()).toContainText("检查记录 51", { timeout: 12000 });
  await expect(rows).toHaveCount(52);
  await expect(rows.nth(50)).toContainText("检查记录 1");

  for (let n = 52; n <= 105; n++) await record(n);
  await expect(rows.first()).toContainText("检查记录 105", { timeout: 12000 });
  await expect(rows).toHaveCount(106);
  await page.getByRole("tab", { name: "检查与依赖" }).click();
  await page.getByRole("tab", { name: "活动", exact: true }).click();
  await expect(rows).toHaveCount(106);
  await expect(rows.locator("strong")).toHaveText([
    ...Array.from({ length: 105 }, (_, i) => "检查记录 " + (105 - i)),
    /创建任务/,
  ]);
  await expect(older).toHaveCount(0);
});

test("短时决策可以按编号查看，执行超过二十次仍保留早期尝试", async ({
  page,
}, info) => {
  test.setTimeout(90000);
  const { post, base, address, detail } = await createTask(
    page,
    "复查交接条件",
  );
  const agent = "handoff";
  const run = async (attempt) => {
    if (attempt !== 3) {
      const { task } = await detail();
      await post(address + "/runs", {
        agent,
        expected_version: task.version,
        retries: 0,
      });
    }
    const claim = await post(base + "/runs/claim", { agent });
    expect(claim.run.attempt).toBe(attempt);
    await post(base + "/runs/" + claim.run.id + "/events", {
      lease_token: claim.lease_token,
      replay_key: randomUUID(),
      ...(attempt === 2
        ? {
            kind: "decision",
            summary: "确认发布范围",
            detail: "是否先交给项目成员验收？",
            recipient_id: claim.run.requested_by,
          }
        : { kind: "fail", summary: "第 " + attempt + " 次未满足发布条件" }),
    });
    if (attempt === 2) {
      const { requests } = await detail();
      await post(base + "/requests/" + requests[0].id + "/answer", {
        answer: "先内部验收",
      });
    }
  };
  for (let i = 1; i <= 3; i++) await run(i);
  await page.goto(address);
  const timeline = page.getByRole("region", { name: "执行轨迹" });
  const attempts = timeline.getByRole("group", { name: "按执行筛选活动" });
  const decision = attempts.getByRole("button", { name: /第 2 次.*请求决策/ });
  await expect(decision).toBeVisible();
  await decision.click();
  await expect(decision).toHaveAttribute("aria-pressed", "true");
  const panel = page.getByRole("tabpanel");
  await expect(panel.getByText("确认发布范围", { exact: true })).toBeVisible();
  await expect(panel.getByText(/未满足发布条件/)).toHaveCount(0);
  await page.screenshot({
    path: info.outputPath("trace-decision.png"),
    animations: "disabled",
  });
  for (let i = 4; i <= 22; i++) await run(i);
  await expect(timeline).toContainText("22 次执行", { timeout: 12000 });
  await expect(decision).toHaveAttribute("aria-pressed", "true");
  await expect(panel.getByText("确认发布范围", { exact: true })).toBeVisible();
  await timeline.getByRole("button", { name: "查看全部" }).click();
  await page.reload();
  await expect(timeline).toContainText("最近 20 次执行");
  await timeline.getByRole("button", { name: "查看更早的执行" }).click();
  await expect(timeline).toContainText("22 次执行");
  await expect(decision).toBeVisible();
  await decision.click();
  await expect(panel.getByText("确认发布范围", { exact: true })).toBeVisible();
  await run(23);
  await expect(timeline).toContainText("23 次执行", { timeout: 12000 });
  await expect(decision).toHaveAttribute("aria-pressed", "true");
  await expect(panel.getByText("确认发布范围", { exact: true })).toBeVisible();
  await expect(attempts.getByRole("button")).toHaveCount(23);
  await page.reload();
  await expect(decision).toHaveAttribute("aria-pressed", "true");
  await expect(attempts.getByRole("button")).toHaveCount(23);
  await expect(panel.getByText("确认发布范围", { exact: true })).toBeVisible();
  await expect(panel.getByText(/未满足发布条件/)).toHaveCount(0);
  expect(
    await page.evaluate(
      () => document.documentElement.scrollWidth <= innerWidth,
    ),
  ).toBe(true);
});

test("旧任务执行记录仍显示来源，可筛选分派人并直达对应轮次", async ({
  page,
}) => {
  test.setTimeout(90000);
  const title = "验证交接报告中的首次执行";
  const { post, base, address, detail } = await createTask(page, title);
  const queue = async () => {
    const { task } = await detail();
    return post(address + "/runs", {
      agent: "release-notes",
      expected_version: task.version,
      retries: 0,
    });
  };
  const first = await queue();
  const claim = await post(base + "/runs/claim", { agent: "release-notes" });
  await post(base + "/runs/" + claim.run.id + "/events", {
    lease_token: claim.lease_token,
    replay_key: randomUUID(),
    kind: "fail",
    summary: "发布前检查未找到归档",
  });
  const second = await queue();
  for (let i = 0; i < 51; i++)
    await post(base + "/tasks", { title: "后续任务 " + i });
  await page.goto(base + "/runs");
  const rows = page.getByRole("link", { name: new RegExp(title) });
  await expect(rows).toHaveCount(2);
  const current = page.getByRole("checkbox", { name: "只看排队和执行中" });
  await current.click();
  await expect(current).toBeChecked();
  await expect(rows).toHaveCount(1);
  await expect(rows).toHaveAttribute("href", address + "#run-" + second.id);
  const owner = page.getByRole("combobox", { name: "按分派人筛选" });
  await owner.click();
  await page
    .locator(".ant-select-item-option")
    .filter({ hasText: (await loadConfig()).env.CLOUDLET_DEV_EMAIL })
    .click();
  await expect(page).toHaveURL(new RegExp(first.requested_by));
  await page.reload();
  await expect(current).toBeChecked();
  await expect(rows).toHaveCount(1);
  await current.click();
  await expect(current).not.toBeChecked();
  await expect(rows).toHaveCount(2);
  await rows.filter({ hasText: "发布前检查未找到归档" }).click();
  await expect(page).toHaveURL(new RegExp("#run-" + first.id + "$"));
  const panel = page.getByRole("tabpanel");
  await expect(panel).toContainText("发布前检查未找到归档");
  await expect(panel).not.toContainText("release-notes / 2");
  await expect(panel.getByRole("button", { name: "显示全部" })).toBeVisible();
  await page.reload();
  await expect(panel).toContainText("发布前检查未找到归档");
  await panel.getByRole("button", { name: "显示全部" }).click();
  await expect(panel).toContainText("release-notes / 2");
  await expect(page).toHaveURL(new RegExp(address + "$"));
  await page.goto(address + "#requests");
  const requests = page.getByRole("tab", { name: /请求/ });
  await expect(requests).toHaveAttribute("aria-selected", "true");
  await page.goto(address + "#run-" + first.id);
  await expect(panel).toContainText("发布前检查未找到归档");
  await page.getByRole("tab", { name: "资源", exact: true }).click();
  await expect(page).toHaveURL(new RegExp(address + "#resources$"));
  await page.reload();
  await expect(
    page.getByRole("tab", { name: "资源", exact: true }),
  ).toHaveAttribute("aria-selected", "true");
  await page.goto(address + "#evidence");
  await expect(
    page.getByRole("tab", { name: "验收", exact: true }),
  ).toHaveAttribute("aria-selected", "true");
  expect(
    await page.evaluate(
      () => document.documentElement.scrollWidth <= innerWidth,
    ),
  ).toBe(true);
});
