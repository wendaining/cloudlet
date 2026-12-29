import { test, expect } from "@playwright/test";
import { createHash, randomUUID } from "node:crypto";
import { execFile } from "node:child_process";
import { fileURLToPath } from "node:url";
import { promisify } from "node:util";
import { loadConfig } from "../../scripts/development/config.mjs";
import { login } from "./navigation.mjs";

async function workspace(page) {
  await login(page, await loadConfig());
  const post = async (path, data) => {
    const response = await page.request.post("/api/v1" + path, { data });
    expect(response.ok(), await response.text()).toBeTruthy();
    return response.json();
  };
  const project = await post("/projects", {
    name: "构建验收 " + randomUUID().slice(0, 8),
  });
  const root = "/projects/" + project.id;
  await page.goto(root);
  await page.getByText("任务组", { exact: true }).click();
  return {
    root,
    write: (path, data) => post(root + path, data),
    read: async (path) => {
      const response = await page.request.get("/api/v1" + root + path);
      expect(response.ok(), await response.text()).toBeTruthy();
      return response.json();
    },
  };
}

async function fits(page) {
  expect(
    await page.evaluate(
      () => document.documentElement.scrollWidth <= innerWidth,
    ),
  ).toBe(true);
}

test("从文件导入任务组，在确认前检查分派和依赖", async ({ page }) => {
  const { read } = await workspace(page);
  await page.getByRole("button", { name: "新建任务组" }).click();
  const dialog = page.getByRole("dialog", { name: "新建任务组" });
  const upload = async (path) => {
    const [picker] = await Promise.all([
      page.waitForEvent("filechooser"),
      dialog.getByRole("button", { name: "导入 JSON" }).click(),
    ]);
    await picker.setFiles(fileURLToPath(new URL(path, import.meta.url)));
  };
  await upload("../../package.json");
  await expect(dialog.getByText(/请检查 title/)).toBeVisible();
  await expect(
    dialog.getByRole("button", { name: "创建任务组" }),
  ).toBeDisabled();
  await upload("../../docs/build-report.json");
  await expect(dialog.getByText("6 项任务，5 条依赖")).toBeVisible();
  await expect(dialog.getByLabel("任务组名称")).toHaveValue(
    "Cloudlet 构建报告",
  );
  await expect(dialog.getByLabel("创建后暂停领取")).toBeChecked();
  expect((await read("/plans")).plans).toHaveLength(0);
  await dialog.getByRole("button", { name: "创建任务组" }).click();
  await expect(page.getByRole("button", { name: "继续执行" })).toBeVisible();
  const id = new URL(page.url()).searchParams.get("plan");
  const { plan, nodes } = await read("/plans/" + id);
  expect(plan.state).toBe("paused");
  expect(plan.agents).toEqual(["build", "report"]);
  expect(nodes.find((n) => n.key === "manifest").review).toBe(true);
  expect(nodes.find((n) => n.key === "publish").blockers).toHaveLength(2);
  await expect(
    page.getByRole("button", { name: "连接执行端 report" }),
  ).toContainText("尚未联系");
  await page.getByText("依赖图", { exact: true }).click();
  const graph = page.getByRole("region", { name: "任务依赖图" });
  await expect(graph.locator(".react-flow__edge-path")).toHaveCount(5);
  const source = graph.getByRole("link", { name: /^#1 / });
  const target = graph.getByRole("link", { name: /^#6 / });
  if (page.viewportSize().width < 768) {
    await expect
      .poll(() =>
        source.locator("strong").evaluate((title) => {
          const zoom = title.getBoundingClientRect().width / title.offsetWidth;
          return zoom * Number.parseFloat(getComputedStyle(title).fontSize);
        }),
      )
      .toBeGreaterThan(10);
    expect((await source.boundingBox()).y).toBeLessThan(
      (await target.boundingBox()).y,
    );
  } else {
    expect((await source.boundingBox()).x).toBeLessThan(
      (await target.boundingBox()).x,
    );
  }
  await fits(page);
});

test("批量分派和依赖图，暂停、停止、恢复及人工验收", async ({ page }, info) => {
  test.setTimeout(100000);
  const errors = [];
  page.on("pageerror", (err) => errors.push(err.message));
  const { root, write, read } = await workspace(page);
  await page.getByRole("button", { name: "新建任务组" }).click();
  const dialog = page.getByRole("dialog", { name: "新建任务组" });
  await dialog.getByLabel("任务组名称").fill("发布前的版本检查");
  await dialog.getByLabel("共同要求").fill("完成结果中写明完整的版本编号");
  await dialog
    .getByLabel("批量任务标题")
    .fill("核对商品目录\n核对静态资源\n汇总交付清单");
  await dialog.getByRole("button", { name: /加入清单/ }).click();
  await dialog.getByRole("checkbox", { name: "完成前由我验收" }).check();
  await dialog.getByRole("button", { name: /汇总交付清单/ }).click();
  await dialog.getByLabel("任务标识").fill("release");
  await dialog.getByRole("combobox", { name: "前置任务" }).click();
  for (const title of ["核对商品目录", "核对静态资源"]) {
    await page
      .locator(".ant-select-item-option-content")
      .filter({ hasText: title })
      .click();
  }
  await page.keyboard.press("Escape");
  await dialog.getByLabel("任务说明").fill("整理两份版本记录。");
  await expect(dialog.getByText("3 项任务，2 条依赖")).toBeVisible();
  await dialog.getByRole("checkbox", { name: "创建后暂停领取" }).check();
  await page.screenshot({
    path: info.outputPath("plan-editor.png"),
    fullPage: true,
  });
  await dialog.getByRole("button", { name: "创建任务组" }).click();
  await expect(dialog).toBeHidden();
  await expect(page.getByText("已暂停", { exact: true })).toBeVisible();
  await fits(page);
  const id = new URL(page.url()).searchParams.get("plan");
  const claim = () => write("/runs/claim", { agent: "codex", plan_id: id });
  expect((await claim()).run).toBeUndefined();
  const group = await read("/plans/" + id);
  expect(group.nodes[2].key).toBe("release");
  expect(group.nodes[2].blockers).toHaveLength(2);
  const card = (title) => page.getByRole("article", { name: "任务 " + title });
  await expect(card("汇总交付清单")).toContainText("等待前置");
  await page.getByRole("button", { name: "连接执行端 codex" }).click();
  const connect = page.getByRole("dialog", { name: "连接本地 Codex" });
  await expect(connect).toContainText("--plan " + id + " --parallel 2");
  await expect(connect).toContainText("--worktrees");
  await page.keyboard.press("Escape");
  await page.getByRole("button", { name: "继续执行" }).click();
  await expect(page.getByRole("button", { name: "暂停领取" })).toBeVisible();
  const first = await claim();
  await page.getByRole("button", { name: "暂停领取" }).click();
  await expect(page.getByText("已暂停", { exact: true })).toBeVisible();
  expect((await claim()).run).toBeUndefined();
  expect((await read("/plans/" + id)).plan.running_count).toBe(1);
  await page.getByRole("button", { name: "停止", exact: true }).click();
  await page.getByRole("button", { name: "停止执行", exact: true }).click();
  await expect(page.getByText("已停止", { exact: true })).toBeVisible();
  const stopped = await read("/tasks/" + first.run.task_id);
  expect(stopped.runs.map((r) => r.state)).toEqual(["queued", "cancelled"]);
  await page.getByRole("button", { name: "继续执行" }).click();
  await expect(page.getByRole("button", { name: "暂停领取" })).toBeVisible();
  const runs = [await claim(), await claim()];
  const review = runs.find((c) => c.detail.plan.key === "t1");
  const assets = runs.find((c) => c.detail.plan.key === "t2");
  const complete = async (c) => {
    const { stdout } = await promisify(execFile)("git", ["rev-parse", "HEAD"]);
    return write("/runs/" + c.run.id + "/events", {
      kind: "complete",
      summary: c.detail.task.title + " " + stdout.trim(),
      replay_key: randomUUID(),
      lease_token: c.lease_token,
      verification: {
        name: "git rev-parse HEAD",
        exit_code: 0,
        sha256: createHash("sha256").update(stdout).digest("hex"),
        git_commit: stdout.trim(),
      },
    });
  };
  await complete(review);
  await page.reload();
  await expect(card("核对商品目录")).toContainText("待验收");
  await expect(card("核对静态资源")).toContainText("执行中");
  await expect(card("核对静态资源").getByTitle("本轮用时")).toContainText("秒");
  await page.screenshot({
    path: info.outputPath("plan-board.png"),
    fullPage: true,
  });
  await page.getByText("依赖图", { exact: true }).click();
  const graph = page.getByRole("region", { name: "任务依赖图" });
  await expect(graph.getByRole("link", { name: /^#[123] / })).toHaveCount(3);
  await expect(graph.locator(".react-flow__edge-path")).toHaveCount(2);
  await fits(page);
  await page.screenshot({
    path: info.outputPath("plan-graph.png"),
    fullPage: true,
  });
  await graph.getByRole("link", { name: /汇总交付清单/ }).click();
  await expect(
    page.getByRole("heading", { name: "汇总交付清单", exact: true }),
  ).toBeVisible();
  await page.getByRole("link", { name: "返回任务板" }).click();
  await expect(graph).toBeVisible();
  await page.getByText("执行进度", { exact: true }).click();
  await complete(assets);
  expect((await claim()).run).toBeUndefined();
  await page.getByRole("button", { name: "验收任务" }).click();
  const modal = page.getByRole("dialog", { name: "验收任务" });
  await modal.getByRole("radio", { name: "验收通过" }).check();
  await modal.getByLabel("答复内容").fill("两个版本号已经核对。");
  await modal.getByRole("button", { name: "提交验收结果" }).click();
  await expect(modal).toBeHidden();
  const last = await claim();
  expect(last.run.task_id).toBe(group.nodes[2].task.id);
  await complete(last);
  await expect(page.getByText("3 / 3 已完成")).toBeVisible({ timeout: 10000 });
  await expect(page).toHaveURL(new RegExp(root + "\\?view=plans&plan=" + id));
  await fits(page);
  expect(errors).toEqual([]);
});

test("选择已有任务并将失败的分支重新分派给另一执行端", async ({
  page,
}, info) => {
  test.setTimeout(90000);
  const { write, read } = await workspace(page);
  const a = await write("/tasks", { title: "核对发布分支" });
  const b = await write("/tasks", { title: "检查变更记录" });
  const other = await write("/tasks", { title: "在其他队列中" });
  await write("/tasks/" + other.id + "/runs", {
    agent: "another",
    expected_version: other.version,
  });
  await write("/tasks/" + b.id + "/dependencies", { blocker_id: a.id });
  await page.getByRole("button", { name: "新建任务组" }).click();
  const dialog = page.getByRole("dialog", { name: "新建任务组" });
  await dialog.getByLabel("任务组名称").fill("发布复核");
  const agents = dialog.getByRole("combobox", { name: "执行端", exact: true });
  await agents.fill("second");
  await agents.press("Enter");
  await agents.press("Escape");
  await expect(agents).toHaveAttribute("aria-expanded", "false");
  await dialog.getByText("已有任务", { exact: true }).click();
  const existing = dialog.getByRole("combobox", { name: "已有任务" });
  await existing.click();
  const option = (title) =>
    page
      .locator(".ant-select-dropdown:visible .ant-select-item-option-content")
      .filter({ hasText: title });
  await expect(option(a.title)).toBeVisible();
  await expect(option(other.title)).toHaveCount(0);
  await option(a.title).click();
  await option(b.title).click();
  await existing.press("Escape");
  await expect(option(b.title)).toBeHidden();
  await dialog.getByRole("button", { name: /加入清单 2/ }).click();
  await expect(dialog.getByText("已有任务 #" + a.number)).toBeVisible();
  await dialog.getByRole("combobox", { name: "指定执行端" }).click();
  await option("codex").click();
  await dialog.getByRole("button", { name: "创建任务组" }).click();
  await expect(dialog).toBeHidden();
  const id = new URL(page.url()).searchParams.get("plan");
  const claim = (agent) => write("/runs/claim", { agent, plan_id: id });
  expect((await claim("second")).run).toBeUndefined();
  const started = await claim("codex");
  expect(started.run.task_id).toBe(a.id);
  const result = await Promise.allSettled([
    promisify(execFile)("git", [
      "rev-parse",
      "--verify",
      "refs/heads/" + randomUUID(),
    ]),
  ]);
  expect(result[0].status).toBe("rejected");
  const reason = "未找到发布分支，Git 退出码 " + result[0].reason.code;
  await write("/runs/" + started.run.id + "/events", {
    kind: "fail",
    summary: reason,
    lease_token: started.lease_token,
    replay_key: randomUUID(),
  });
  await page.reload();
  await expect(page.getByText(reason, { exact: true })).toBeVisible();
  await page.getByRole("button", { name: "重新分派", exact: true }).click();
  const retry = page.getByRole("dialog", { name: "重新分派任务" });
  await retry.getByRole("combobox", { name: "重新分派给" }).click();
  await option("second").click();
  await retry.getByRole("button", { name: "重新分派" }).click();
  await expect(retry).toBeHidden();
  expect((await claim("codex")).run).toBeUndefined();
  const next = await claim("second");
  expect(next.run.task_id).toBe(a.id);
  expect(next.run.attempt).toBe(2);
  expect(
    next.detail.activity.some((event) => event.summary === reason),
  ).toBeTruthy();
  const plan = await read("/plans/" + id);
  expect(plan.nodes[1].blockers[0].id).toBe(a.id);
  await page.getByText("按执行端", { exact: true }).click();
  const second = page.getByRole("region", { name: "second", exact: true });
  await expect(
    second.getByRole("article", { name: /核对发布分支/ }),
  ).toBeVisible({ timeout: 10000 });
  await expect(
    page.getByRole("region", { name: "共享领取", exact: true }),
  ).toContainText("检查变更记录");
  await page.getByLabel("搜索组内任务").fill("检查变更");
  await expect(page.getByRole("article", { name: /检查变更记录/ })).toHaveCount(
    1,
  );
  await expect(page.getByRole("article", { name: /核对发布分支/ })).toHaveCount(
    0,
  );
  await fits(page);
  await page.screenshot({
    path: info.outputPath("plan-retry.png"),
    fullPage: true,
  });
  await write("/runs/" + next.run.id + "/cancel", { reason: "完成重试检查" });
});

test("大组按任务查看前置和直接下游，切换全图保留每条依赖", async ({
  page,
}, info) => {
  test.setTimeout(60000);
  const { root, write } = await workspace(page);
  const sources = Array.from({ length: 5 }, (_, i) => ({
    key: "build" + i,
    title: "检查构建 " + (i + 1),
  }));
  const consumers = Array.from({ length: 10 }, (_, i) => ({
    key: "site" + i,
    title: "核对站点 " + (i + 1),
    depends_on: ["package"],
  }));
  const group = await write("/plans", {
    request_id: randomUUID(),
    title: "核对网站版本",
    max_parallel: 3,
    agents: ["build", "verify"],
    tasks: [
      ...sources,
      {
        key: "package",
        title: "汇总构建结果",
        depends_on: sources.map((t) => t.key),
      },
      ...consumers,
    ],
  });
  await page.goto(root + "?view=plans&layout=graph&plan=" + group.plan.id);
  const before = page.getByRole("region", { name: "前置任务" });
  const after = page.getByRole("region", { name: "直接下游" });
  await expect(before.getByRole("link")).toHaveCount(5);
  await expect(after.getByRole("link")).toHaveCount(10);
  await fits(page);
  await page.screenshot({
    path: info.outputPath("plan-context.png"),
    fullPage: true,
  });
  await before.getByRole("button", { name: "查看 #1 的关系" }).click();
  await expect(after.getByRole("link")).toHaveCount(1);
  await expect(after.getByRole("link")).toContainText("汇总构建结果");
  await page.getByRole("button", { name: "完整依赖图" }).click();
  await expect(page.locator(".react-flow__edge-path")).toHaveCount(15);
  await page.getByLabel("搜索组内任务").fill("核对站点 3");
  await expect(before.getByRole("link")).toHaveCount(1);
  await expect(before.getByRole("link")).toContainText("汇总构建结果");
  await expect(after.getByRole("link")).toHaveCount(0);
  await fits(page);
});

test("自动发现其他客户端创建的任务组并保留当前选择", async ({ page }) => {
  test.setTimeout(45000);
  const { write } = await workspace(page);
  await expect(page.getByText("还没有任务组")).toBeVisible();
  const dispatch = (title) =>
    write("/plans", {
      title,
      agents: ["build"],
      max_parallel: 1,
      request_id: randomUUID(),
      tasks: [{ key: "verify", title: "核对" + title }],
    });
  const first = await dispatch("公共接口");
  await expect(page.getByRole("article", { name: /核对公共接口/ })).toBeVisible(
    { timeout: 14000 },
  );
  const second = await dispatch("部署清单");
  const selector = page.getByRole("combobox", { name: "切换任务组" });
  await selector.click();
  const choose = page
    .locator(".ant-select-item-option-content")
    .filter({ hasText: "部署清单" });
  await expect(choose).toBeVisible({ timeout: 14000 });
  expect(new URL(page.url()).searchParams.get("plan")).toEqual(first.plan.id);
  await choose.click();
  await expect(
    page.getByRole("article", { name: /核对部署清单/ }),
  ).toBeVisible();
  expect(new URL(page.url()).searchParams.get("plan")).toEqual(second.plan.id);
});
