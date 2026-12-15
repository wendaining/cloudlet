import { randomUUID } from "node:crypto";
import { test, expect } from "@playwright/test";
import { loadConfig } from "../../scripts/development/config.mjs";
import { capture } from "../../scripts/development/process.mjs";
import { login, navigate } from "./navigation.mjs";

test("只读成员关注并核对新活动、决策和已处理请求", async ({
  page,
  request,
}, info) => {
  test.setTimeout(95000);
  const config = await loadConfig();
  const user = `watch-${randomUUID()}@cloudlet.local`;
  const password = randomUUID();
  const errors = [];
  page.on("pageerror", (error) => errors.push(error.message));
  await capture("go", ["run", "./cmd/admin", "seed-development"], {
    ...config.env,
    CLOUDLET_ENV: "development",
    CLOUDLET_DEV_EMAIL: user,
    CLOUDLET_DEV_PASSWORD: password,
  });
  const post = async (path, data) => {
    const res = await request.post("/api/v1" + path, { data });
    expect(res.ok(), `${path} HTTP ${res.status()}`).toBeTruthy();
    return res.json();
  };
  await post("/auth/login", {
    email: config.env.CLOUDLET_DEV_EMAIL,
    password: config.env.CLOUDLET_DEV_PASSWORD,
  });
  const project = await post("/projects", {
    name: "通知检查 " + randomUUID().slice(0, 8),
  });
  const base = "/projects/" + project.id;
  const viewer = await post(base + "/members", { email: user, role: "viewer" });
  const task = await post(base + "/tasks", { title: "验收发布页面" });
  const second = await post(base + "/tasks", { title: "发布线上文档" });
  const address = base + "/tasks/" + task.id;
  await post(address + "/activity", { summary: "关注之前的活动" });
  await login(page, {
    env: { CLOUDLET_DEV_EMAIL: user, CLOUDLET_DEV_PASSWORD: password },
  });
  await page.goto(address);
  await expect(page.getByRole("button", { name: "交给 Agent" })).toHaveCount(0);
  await page.getByRole("button", { name: "关注任务" }).click();
  await expect(page.getByRole("button", { name: "停止关注" })).toBeVisible();
  await post(address + "/activity", { summary: "已完成页面检查" });
  await post(base + "/tasks/" + second.id + "/activity", {
    summary: "线上文档已经就绪",
  });
  await navigate(page, "收件箱");
  await expect(page).toHaveURL(/\/inbox\?view=updates$/);
  const feed = page.getByRole("region", { name: "关注更新列表" });
  await expect(feed.getByText("已完成页面检查", { exact: true })).toBeVisible();
  await expect(feed.getByText("关注之前的活动")).toHaveCount(0);
  await expect(feed.getByText("线上文档已经就绪")).toHaveCount(0);
  await expect(page.getByRole("heading", { name: "关注更新" })).toBeVisible();
  await page.getByText("待处理", { exact: true }).click();
  await expect(page.getByRole("heading", { name: "需要我处理" })).toBeVisible();
  await page.getByText("更新 1", { exact: true }).click();
  await post(address + "/activity", { summary: "新的交接记录" });
  await feed
    .getByRole("article")
    .filter({ hasText: "已完成页面检查" })
    .getByRole("button", { name: "标记已读" })
    .click();
  await feed.getByRole("checkbox", { name: "只看未读" }).click();
  await expect(feed.getByText("新的交接记录")).toBeVisible();
  await expect(feed.getByText("已完成页面检查")).toHaveCount(0);
  await feed.getByRole("button", { name: "标记已读" }).click();
  await expect(feed.getByText("没有未读更新")).toBeVisible();
  await expect(page).toHaveURL(/\/inbox\?view=updates$/);
  await expect(page.getByRole("heading", { name: "关注更新" })).toBeVisible();
  const response = await request.get("/api/v1/inbox/watches");
  expect((await response.json()).watches).toEqual([]);

  const question = await post(address + "/requests", {
    kind: "decision",
    title: "选择发布范围",
    body: "发布到哪一个环境？",
    blocking: true,
    recipient_id: viewer.user_id,
  });
  await page.goto("/inbox");
  await expect(page).toHaveURL(/\/inbox\?view=open$/);
  const menu = page.getByRole("button", { name: "打开导航" });
  if (await menu.isVisible()) await menu.click();
  const entry = page.getByRole("link", { name: "收件箱", exact: true });
  await expect(entry.getByLabel("1 个待答复请求")).toBeVisible();
  await expect(entry.getByLabel("1 条未读更新")).toBeVisible();
  await page.screenshot({
    path: info.outputPath("inbox-pending.png"),
    animations: "disabled",
  });
  if (await page.getByRole("dialog").isVisible())
    await page.keyboard.press("Escape");
  await page.getByLabel("答复内容").fill("先供内部验证");
  await page.getByRole("button", { name: "提交答复" }).click();
  await expect(page.getByText("没有待答复的请求")).toBeVisible();
  await expect(page.getByText("更新 1", { exact: true })).toBeVisible();
  await expect(page).toHaveURL(/\/inbox\?view=open$/);
  await page.getByText("已处理", { exact: true }).click();
  const history = page.getByRole("region", { name: "已处理记录" });
  await expect(history).toContainText(question.title);
  await expect(history).toContainText("先供内部验证");
  await history.getByRole("link", { name: /验收发布页面/ }).click();
  await expect(page).toHaveURL(new RegExp(task.id + "#requests$"));
  await expect(page.getByRole("tabpanel")).toContainText("先供内部验证");

  await navigate(page, "执行记录");
  await page.getByText("项目活动", { exact: true }).click();
  const activity = page.getByRole("region", { name: "项目活动列表" });
  await expect(activity.getByText("线上文档已经就绪")).toBeVisible();
  const filter = activity.getByRole("checkbox", { name: "只看请求与决策" });
  await filter.click();
  await expect(filter).toBeChecked();
  await expect(activity.getByText("线上文档已经就绪")).toHaveCount(0);
  await expect(activity.getByText("先供内部验证")).toBeVisible();
  await page.screenshot({
    path: info.outputPath("project-activity.png"),
    fullPage: true,
    animations: "disabled",
  });
  expect(
    await page.evaluate(
      () => document.documentElement.scrollWidth <= innerWidth,
    ),
  ).toBe(true);
  await navigate(page, "收件箱");
  await page.getByText("已关注", { exact: true }).click();
  await expect(
    page.getByRole("region", { name: "关注任务列表" }),
  ).toContainText("验收发布页面");
  await page.getByRole("button", { name: "停止关注" }).click();
  await expect(page.getByText("尚未关注任务")).toBeVisible();
  await post(address + "/activity", { summary: "停止关注后的记录" });
  await page.getByText(/^更新( \d+)?$/).click();
  await expect(feed.getByText("暂无关注更新")).toBeVisible();
  await page.getByText("已处理", { exact: true }).click();
  await expect(history).toContainText("先供内部验证");
  const removed = await request.delete(
    "/api/v1" + base + "/members/" + viewer.user_id,
  );
  expect(removed.status()).toBe(204);
  await page.reload();
  await expect(page.getByText("还没有已处理的请求")).toBeVisible();
  await expect(page.getByText("先供内部验证")).toHaveCount(0);
  expect(errors).toEqual([]);
});
