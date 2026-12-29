import { test, expect } from "@playwright/test";
import { createHash, randomUUID } from "node:crypto";
import { execFile } from "node:child_process";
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
