import { randomUUID } from "node:crypto";
import { test, expect } from "@playwright/test";
import { loadConfig } from "../../scripts/development/config.mjs";
import { capture } from "../../scripts/development/process.mjs";
import { login } from "./navigation.mjs";

async function projectWithOwners(page) {
  const config = await loadConfig();
  await login(page, config);
  const post = async (path, data) => {
    const response = await page.request.post("/api/v1" + path, { data });
    expect(response.ok(), await response.text()).toBe(true);
    return response.json();
  };
  const suffix = randomUUID().slice(0, 8);
  const project = await post("/projects", { name: "版本评审 " + suffix });
  const root = "/projects/" + project.id;
  const email = "reviewer-" + suffix + "@cloudlet.local";
  await capture("go", ["run", "./cmd/admin", "seed-development"], {
    ...config.env,
    CLOUDLET_ENV: "development",
    CLOUDLET_DEV_EMAIL: email,
    CLOUDLET_DEV_PASSWORD: randomUUID(),
  });
  const member = await post(root + "/members", { email, role: "developer" });
  const account = await page.request.get("/api/v1/auth/session");
  expect(account.ok()).toBe(true);
  const { user } = await account.json();
  const create = (title, next, owner) =>
    post(root + "/tasks", { title, owner_id: owner, next_step: next });
  await create("核实当前版本", "逐字比较提交编号", user.id);
  const assigned = await create("确认发布范围", "选择站点", member.user_id);
  await post(root + "/tasks/" + assigned.id + "/transitions", {
    action: "wait",
    expected_version: assigned.version,
    waiting_reason: "等待负责人确认公开范围",
  });
  const unassigned = await create("校验静态文件", "确认压缩包摘要");
  const dependent = await create("整理发布记录", "补充验收说明", user.id);
  await post(root + "/tasks/" + dependent.id + "/dependencies", {
    blocker_id: unassigned.id,
  });
  return { root, member, user };
}

test("列表和看板显示负责人、下一步与等待原因，切换筛选不会混用负责人条件", async ({
  page,
}, info) => {
  test.setTimeout(90000);
  const { root, member, user } = await projectWithOwners(page);
  const requests = [];
  page.on("request", (request) => {
    const url = new URL(request.url());
    if (
      request.method() === "GET" &&
      url.pathname === "/api/v1" + root + "/tasks"
    )
      requests.push(url.searchParams);
  });
  await page.goto(root);
  const list = page.getByRole("region", { name: "任务列表" });
  const cards = list.getByRole("link");
  const row = (title) => cards.filter({ hasText: title });
  const picker = list.getByRole("combobox", { name: "按负责人筛选" });
  const choose = async (label) => {
    await picker.focus();
    await picker.fill(label);
    await picker.press("Enter");
  };
  await expect(cards).toHaveCount(4);
  await expect(row("核实当前版本")).toContainText(user.email);
  await expect(row("核实当前版本")).toContainText(/下一步.*逐字比较提交编号/);
  await expect(row("确认发布范围")).toContainText(member.email);
  await expect(row("确认发布范围")).toContainText(
    /等待原因.*等待负责人确认公开范围/,
  );
  await expect(row("确认发布范围")).not.toContainText("选择站点");
  await expect(row("校验静态文件")).toContainText("未分配");
  await expect(row("整理发布记录")).toContainText("等待前置任务完成");
  await page.screenshot({
    path: info.outputPath("owners-list.png"),
    fullPage: true,
    animations: "disabled",
  });
  await choose(member.email);
  await expect(cards).toHaveCount(1);
  await expect(row("确认发布范围")).toBeVisible();
  expect(new URL(page.url()).searchParams.get("owner_id")).toBe(member.user_id);
  await page.reload();
  await expect(cards).toHaveCount(1);
  await expect(row("确认发布范围")).toBeVisible();
  await list.getByRole("combobox", { name: "按状态筛选" }).click();
  await page
    .locator(".ant-select-item-option-content")
    .getByText("等待中", { exact: true })
    .click();
  await list.getByRole("textbox", { name: "搜索任务" }).fill("范围");
  await expect(row("确认发布范围")).toBeVisible();
  await list.getByText("看板", { exact: true }).click();
  await expect(row("确认发布范围")).toContainText(member.email);
  await expect(row("确认发布范围")).toContainText("等待负责人确认公开范围");
  await expect(row("确认发布范围")).toBeInViewport();
  const filtered = page.url();
  await row("确认发布范围").press("Enter");
  await expect(page.getByRole("article", { name: "任务详情" })).toBeVisible();
  await page.getByRole("link", { name: "返回任务板", exact: true }).click();
  await expect(page).toHaveURL(filtered);
  await expect(row("确认发布范围")).toBeInViewport();
  expect(
    await page.evaluate(
      () => document.documentElement.scrollWidth <= innerWidth,
    ),
  ).toBe(true);
  await list.getByRole("button", { name: "我负责的" }).click();
  await expect(list.getByText("没有符合条件的任务")).toBeVisible();
  expect(new URL(page.url()).searchParams.get("status")).toBe("waiting");
  expect(new URL(page.url()).searchParams.get("q")).toBe("范围");
  await list.getByRole("button", { name: "清除筛选" }).click();
  await expect(cards).toHaveCount(4);
  expect(new URL(page.url()).searchParams.get("view")).toBe("board");
  await page.screenshot({
    path: info.outputPath("owners-board.png"),
    fullPage: true,
    animations: "disabled",
  });
  await list.getByRole("button", { name: "我负责的" }).click();
  await expect(cards).toHaveCount(2);
  await choose("未分配");
  await expect(cards).toHaveCount(1);
  await expect(row("校验静态文件")).toBeVisible();
  expect(new URL(page.url()).searchParams.get("unassigned")).toBe("true");
  await list.getByRole("button", { name: "对照评测" }).click();
  await expect(list.getByText("没有符合条件的任务")).toBeVisible();
  await list.getByRole("button", { name: "项目任务" }).click();
  await expect(cards).toHaveCount(4);
  expect(
    requests.some(
      (p) =>
        p.get("owner_id") === member.user_id &&
        p.get("status") === "waiting" &&
        p.get("q") === "范围",
    ),
  ).toBe(true);
  expect(requests.some((p) => p.get("mine") === "true")).toBe(true);
  expect(requests.some((p) => p.get("unassigned") === "true")).toBe(true);
  expect(
    requests.some((p) => p.get("trial") === "true" && !p.has("unassigned")),
  ).toBe(true);
  for (const params of requests)
    expect(
      ["owner_id", "mine", "unassigned"].filter((k) => params.has(k)).length,
    ).toBeLessThanOrEqual(1);
});

test("已离开项目的负责人和未分配任务保持区分", async ({ page }) => {
  test.setTimeout(60000);
  const { root, member } = await projectWithOwners(page);
  const removed = await page.request.delete(
    `/api/v1${root}/members/${member.user_id}`,
  );
  expect(removed.status()).toBe(204);
  await page.goto(root);
  const list = page.getByRole("region", { name: "任务列表" });
  const cards = list.getByRole("link");
  const previous = cards.filter({ hasText: "确认发布范围" });
  await expect(previous).toContainText("负责人已离开项目");
  await expect(previous).not.toContainText("未分配");
  await expect(previous).not.toContainText(member.email);
  await page.goto(root + "?owner_id=" + member.user_id);
  await expect(cards).toHaveCount(1);
  await expect(previous).toBeVisible();
  await expect(list.getByText("已离开项目", { exact: true })).toBeVisible();
  const picker = list.getByRole("combobox", { name: "按负责人筛选" });
  await picker.fill("未分配");
  await picker.press("Enter");
  await expect(previous).toHaveCount(0);
  await expect(cards).toHaveCount(1);
  await expect(cards).toContainText("校验静态文件");
  await page.goto(
    root + "?mine=true&owner_id=" + member.user_id + "&unassigned=true",
  );
  await expect(cards).toHaveCount(2);
  await expect(list.getByRole("alert")).toHaveCount(0);
});
