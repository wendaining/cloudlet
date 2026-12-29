import { randomUUID } from "node:crypto";
import { zipSync, strToU8 } from "fflate";
import { expect, test } from "@playwright/test";
import { loadConfig } from "../../scripts/development/config.mjs";
import { login, navigate } from "./navigation.mjs";

async function workspace(page) {
  const config = await loadConfig();
  await login(page, config);
  await navigate(page, "全部项目");
  await page
    .getByRole("textbox", { name: "项目名称" })
    .fill("任务验收 " + Date.now());
  await page.getByRole("button", { name: "创建项目", exact: true }).click();
  await expect(page.getByRole("heading", { name: "任务板" })).toBeVisible();
  return new URL(page.url()).pathname.split("/")[2];
}

async function createTask(page, name) {
  await page.getByRole("button", { name: "新建任务" }).click();
  const dialog = page.getByRole("dialog", { name: "新建任务" });
  await dialog.getByLabel("任务名称").fill(name);
  await dialog
    .getByLabel("要求与验收条件")
    .fill("确认当前版本可用并且已记录核实方式。");
  await dialog.getByLabel("下一步").fill("读取公开页面。");
  await dialog.getByRole("button", { name: "创建任务" }).click();
  await expect(page.getByRole("heading", { name, exact: true })).toBeVisible();
  return new URL(page.url()).pathname.split("/").at(-1);
}

async function more(page, name) {
  await page.getByRole("button", { name: "更多任务操作" }).click();
  await page.getByRole("menuitem", { name, exact: true }).click();
}

test("检查项、阻塞请求、跨页答复与验收", async ({ page }, info) => {
  test.setTimeout(90000);
  const errors = [];
  page.on("pageerror", (error) => errors.push(error.message));
  const project = await workspace(page);
  const id = await createTask(page, "检查本次发布");
  const taskURL = page.url();
  await page.getByRole("tab", { name: "检查与依赖" }).click();
  await page.getByRole("textbox", { name: "检查项" }).fill("确认页面标题");
  await page.getByRole("button", { name: "添加", exact: true }).click();
  const check = page.getByRole("checkbox", { name: "确认页面标题" });
  await expect(check).toBeVisible();
  await check.click();
  await expect(check).toBeChecked();
  await more(page, "发起请求");
  const ask = page.getByRole("dialog", { name: "发起请求" });
  await ask.getByLabel("请求标题").fill("选择发布范围");
  await ask.getByLabel("请求内容").fill("现在发布预览吗？");
  await ask.getByRole("button", { name: "发送请求" }).click();
  await expect(
    page.getByRole("heading", { name: "选择发布范围" }),
  ).toBeVisible();
  await navigate(page, "收件箱");
  await expect(page.getByRole("heading", { name: "需要我处理" })).toBeVisible();
  const card = page.getByRole("article").filter({
    has: page.locator(`a[href="/projects/${project}/tasks/${id}"]`),
  });
  await card.getByRole("textbox", { name: "答复内容" }).fill("先发布预览");
  await card.getByRole("button", { name: "提交答复" }).click();
  await expect(card).toHaveCount(0);
  await page.goto(taskURL);
  await page.getByRole("tab", { name: /请求/ }).click();
  await expect(page.getByText("先发布预览", { exact: true })).toBeVisible();
  await more(page, "手动开始");
  await page.getByRole("button", { name: "确认手动开始" }).click();
  await page.getByRole("button", { name: "完成任务", exact: true }).click();
  await page.getByLabel("完成结果与验收依据").fill("已核实标题");
  await page.getByRole("button", { name: "确认完成任务" }).click();
  await expect(
    page.getByRole("button", { name: "重新打开", exact: true }),
  ).toBeVisible();
  await page.reload();
  await expect(
    page
      .getByRole("article", { name: "任务详情" })
      .getByText("已核实标题", { exact: true }),
  ).toBeVisible();
  const response = await page.request.get(
    `/api/v1/projects/${project}/tasks/${id}`,
  );
  expect(response.ok()).toBeTruthy();
  const saved = await response.json();
  expect(saved.task.status).toBe("done");
  expect(saved.checklist[0].completed_at).toBeTruthy();
  expect(saved.requests[0].answer).toBe("先发布预览");
  await expect(
    page.getByRole("button", { name: "重新打开", exact: true }),
  ).toBeVisible();
  expect(
    await page.evaluate(
      () => document.documentElement.scrollWidth <= innerWidth,
    ),
  ).toBe(true);
  await page.screenshot({ path: info.outputPath("task.png"), fullPage: true });
  expect(errors).toEqual([]);
});

test("分派、取消、目标关联、知识来源和看板筛选", async ({ page }, info) => {
  test.setTimeout(90000);
  const project = await workspace(page);
  const id = await createTask(page, "核对验收清单");
  await page.getByRole("button", { name: "交给 Agent" }).click();
  await page.getByRole("button", { name: "确认分派" }).click();
  await page.getByRole("button", { name: "取消执行" }).click();
  await page.getByLabel("取消原因").fill("本地尚未启动执行端");
  await page.getByRole("button", { name: "确认取消执行" }).click();
  await expect(page.getByText(/已取消/).first()).toBeVisible();
  await navigate(page, "执行记录");
  await expect(page).toHaveURL(/\/runs$/);
  await expect(page.getByRole("link", { name: /核对验收清单/ })).toBeVisible();
  await navigate(page, "目标");
  await page.getByRole("button", { name: "新建目标" }).click();
  await page.getByLabel("目标名称").fill("验证交付");
  await page.getByLabel("验收标准").fill("核实所有任务");
  await page.getByRole("button", { name: "创建目标" }).click();
  await page.getByRole("combobox", { name: "关联已有任务" }).click();
  await page
    .locator(".ant-select-item-option-content")
    .filter({ hasText: "核对验收清单" })
    .click();
  await expect(page.getByText("0 / 1 已完成")).toBeVisible();
  await page.getByRole("button", { name: "记录评审" }).click();
  await page.getByLabel("评审依据").fill("已经建立可复验的清单");
  await page.getByRole("button", { name: "保存评审" }).click();
  await expect(page.getByRole("dialog", { name: "记录目标评审" })).toBeHidden();
  await expect(page.getByText("已经建立可复验的清单")).toBeVisible();
  await navigate(page, "知识库");
  await page.getByRole("button", { name: "新建知识" }).click();
  const form = page.getByRole("dialog", { name: "新建知识" });
  await form.getByLabel("标题").fill("验收方法");
  await form.getByLabel("正文").fill("从发布页读取当前版本");
  await form.getByLabel("来源任务").click();
  await page
    .locator(".ant-select-item-option-content")
    .filter({ hasText: "核对验收清单" })
    .click();
  await form.getByRole("button", { name: "保存知识" }).click();
  await page.getByRole("link", { name: "打开来源任务" }).click();
  await expect(page).toHaveURL(
    new RegExp("/projects/" + project + "/tasks/" + id + "$"),
  );
  await navigate(page, "任务板");
  await page.getByText("看板", { exact: true }).click();
  await page.getByRole("textbox", { name: "搜索任务" }).fill("未登记的标题");
  await expect(page.getByText("没有符合条件的任务")).toBeVisible();
  await page.getByRole("button", { name: "清除筛选" }).click();
  await expect(page.getByRole("link", { name: /核对验收清单/ })).toBeVisible();
  expect(
    await page.evaluate(
      () => document.documentElement.scrollWidth <= innerWidth,
    ),
  ).toBe(true);
  await page.screenshot({ path: info.outputPath("board.png"), fullPage: true });
});

test("实际站点切换后标出过期证据，重新验收并保留历史", async ({
  page,
}, info) => {
  test.setTimeout(60000);
  const project = await workspace(page);
  const task = await createTask(page, "复验站点版本");
  const path = `/api/v1/projects/${project}/sites/preview`;
  const upload = async (html) => {
    const result = await page.request.post(path + "/versions", {
      headers: { "Content-Type": "application/zip" },
      data: Buffer.from(zipSync({ "index.html": strToU8(html) })),
    });
    expect(result.status()).toBe(201);
    return (await result.json()).id;
  };
  const first = await upload(
    "<h1>版本一</h1><script>document.querySelector('h1').remove()</script>",
  );
  const host = `work-${project}.localhost`;
  const published = await page.request.post(
    `${path}/versions/${first}/publish`,
    { data: { hostname: host } },
  );
  expect(published.ok()).toBe(true);
  await page.getByRole("tab", { name: "验收", exact: true }).click();
  await page.getByRole("combobox", { name: "站点名称" }).click();
  await page
    .locator(".ant-select-item-option-content")
    .filter({ hasText: "preview" })
    .click();
  await page.getByLabel("首页应包含的正文").fill("版本一");
  await page.getByRole("button", { name: "执行验收" }).click();
  const detail = page.getByRole("article", { name: "任务详情" });
  await expect(
    detail.getByRole("button", { name: /验收通过 HTTP 200/ }),
  ).toBeVisible();
  const next = await upload("<h1>版本二</h1>");
  const active = await page.request.get(path + "/publication");
  const swapped = await page.request.post(`${path}/versions/${next}/activate`, {
    data: { expected_revision: (await active.json()).revision },
  });
  expect(swapped.ok()).toBe(true);
  await page.reload();
  await detail.getByRole("button", { name: /需要重验/ }).click();
  await detail.getByRole("button", { name: "重新验收" }).click();
  await expect(
    detail.getByRole("button", { name: /验收未通过 HTTP 200/ }),
  ).toBeVisible();
  await detail.getByRole("button", { name: "修改条件" }).click();
  await detail.getByLabel("首页应包含的正文").fill("版本二");
  await detail.getByRole("button", { name: "执行验收" }).click();
  await expect(
    detail.getByRole("button", { name: /验收通过 HTTP 200/ }),
  ).toBeVisible();
  const checks = await page.request.get(
    `/api/v1/projects/${project}/checks?task_id=${task}`,
  );
  const { checks: history, sources } = await checks.json();
  expect(sources[task].title).toBe("复验站点版本");
  expect(history.map((item) => item.passed)).toEqual([true, false, true]);
  expect(history.map((item) => item.version_id)).toEqual([next, next, first]);
  await expect(detail.getByRole("link", { name: "打开预览" })).toBeVisible();
  await detail.getByRole("tabpanel").locator("summary").first().click();
  await expect(
    detail.locator("details[open]").getByText(history[0].response_digest),
  ).toBeVisible();
  const original = detail.locator("details").filter({ hasText: first });
  await original.locator("summary").click();
  const archivedPage = original.getByRole("link", { name: "查看验收首页" });
  await expect(archivedPage).toBeVisible();
  const [archived] = await Promise.all([
    page.context().waitForEvent("page"),
    archivedPage.click(),
  ]);
  await expect(archived).toHaveURL(
    `/api/v1/projects/${project}/checks/${history[2].id}/page`,
  );
  await expect(archived.getByRole("heading", { name: "版本一" })).toBeVisible();
  await archived.close();
  expect(
    await page.evaluate(
      () => document.documentElement.scrollWidth <= innerWidth,
    ),
  ).toBe(true);
  await page.screenshot({
    path: info.outputPath("evidence.png"),
    fullPage: true,
  });
  await detail.getByRole("tab", { name: "资源", exact: true }).click();
  await detail.getByRole("button", { name: "登记资源" }).click();
  const attach = page.getByRole("dialog", { name: "登记资源" });
  await attach.getByLabel("站点版本 ID").fill(next);
  await attach.getByLabel("用途").fill("保留复验依据");
  await attach.getByRole("button", { name: "确认登记" }).click();
  await expect(detail.getByText("保留复验依据")).toBeVisible();
  await detail.getByRole("button", { name: "核对状态" }).click();
  await page.getByLabel("操作原因").fill("核对文件是否存在");
  await page.getByRole("button", { name: "确认核对状态" }).click();
  await expect(page.getByRole("dialog")).toHaveCount(0);
  await expect(detail.getByText(next, { exact: true })).toBeVisible();
  await page.goto(`/projects/${project}/runs?view=checks`);
  await page.getByRole("link", { name: /复验站点版本/ }).click();
  await expect(page).toHaveURL(new RegExp(task + "#evidence$"));
  await expect(
    page.getByRole("tab", { name: "验收", exact: true }),
  ).toHaveAttribute("aria-selected", "true");
  await expect(
    page.getByRole("button", { name: /验收通过 HTTP 200/ }),
  ).toBeVisible();
});

test("负责人可按计划复查目标并停止后续分派", async ({ page }) => {
  const project = await workspace(page);
  await navigate(page, "目标");
  await page.getByRole("button", { name: "新建目标" }).click();
  await page.getByLabel("目标名称").fill("复查公开版本");
  await page.getByLabel("验收标准").fill("核对公共页面的版本");
  await page.getByRole("button", { name: "创建目标" }).click();
  await page.getByRole("button", { name: "安排复查" }).click();
  await page.getByRole("button", { name: "保存计划" }).click();
  await expect(page.getByRole("link", { name: /第 1 次复查 \// })).toBeVisible({
    timeout: 12000,
  });
  await page.getByRole("button", { name: "停止复查" }).click();
  await page.getByRole("button", { name: "确定", exact: true }).click();
  await expect(page.getByText("复查计划未启用。")).toBeVisible();
  await page.reload();
  await page.getByRole("link", { name: /第 1 次复查 \// }).click();
  await expect(
    page.getByRole("heading", { name: /第 1 次复查/ }),
  ).toBeVisible();
  await expect(
    page.getByText("按目标计划复查", { exact: true }).first(),
  ).toBeVisible();
  const result = await page.request.get(`/api/v1/projects/${project}/runs`);
  const history = await result.json();
  expect(history.runs).toHaveLength(1);
  expect(history.runs[0].state).toBe("queued");
});

test("从历史纠正建立对照评测，取消后仍能找到来源和输入", async ({
  page,
}, info) => {
  test.setTimeout(75000);
  const project = await workspace(page);
  const task = await createTask(page, "补充版本说明");
  const root = `/api/v1/projects/${project}`;
  const post = async (path, data) => {
    const response = await page.request.post(root + path, { data });
    expect(response.ok(), await response.text()).toBeTruthy();
    return response.json();
  };
  const queued = await post(`/tasks/${task}/runs`, {
    agent: "verify",
    expected_version: 1,
  });
  const claim = await post("/runs/claim", { agent: "verify" });
  expect(claim.run.id).toBe(queued.id);
  const input = Buffer.from(
    zipSync({ "index.html": strToU8("<h1>版本报告</h1>") }),
  );
  const response = await page.request.post(root + "/sites/report/versions", {
    headers: { "Content-Type": "application/zip" },
    data: input,
  });
  expect(response.status()).toBe(201);
  const version = await response.json();
  await post(`/tasks/${task}/resources`, {
    kind: "file",
    reference: version.id,
    reason: "保存本次报告",
  });
  await post(`/runs/${queued.id}/cancel`, { reason: "保留上传的报告以便评测" });
  const correction = await post(`/tasks/${task}/activity`, {
    summary: "提供查看版本的具体命令",
    detail: "使用 git rev-parse HEAD 核对",
  });
  await page.reload();
  const detail = page.getByRole("article", { name: "任务详情" });
  await detail.getByRole("tab", { name: "验收", exact: true }).click();
  await detail.getByRole("button", { name: "新建评测" }).click();
  const form = page.getByRole("dialog", { name: "创建对照评测" });
  await form.getByLabel("起始文件").click();
  await page
    .locator(".ant-select-item-option-content")
    .filter({ hasText: "report.zip" })
    .click();
  await form.getByLabel("补充要求的来源").click();
  await page
    .locator(".ant-select-item-option-content")
    .filter({ hasText: correction.summary })
    .click();
  await expect(form.getByText(correction.detail)).toBeVisible();
  await form
    .getByLabel("两组共同的原始要求")
    .fill("在页面末尾加入版本复查方法");
  await form.getByLabel("交付文件必须包含的文本").fill("git rev-parse HEAD");
  await form.getByRole("button", { name: "创建两项评测任务" }).click();
  await expect(form).toHaveCount(0);
  await expect(detail.getByText(/cloudlet agent evaluate/)).toBeVisible();
  const cases = await page.request.get(`${root}/tasks/${task}/evaluations`);
  expect(cases.ok()).toBeTruthy();
  const [ev] = (await cases.json()).evaluations;
  expect(ev.trials.map((t) => t.state)).toEqual(["queued", "queued"]);
  expect(ev.correction_event_id).toBe(correction.id);
  const source = await detail
    .getByRole("link", { name: "起始文件 report.zip" })
    .getAttribute("href");
  expect(await (await page.request.get(source)).body()).toEqual(input);
  await detail.getByRole("link", { name: "查看执行轨迹" }).first().click();
  await expect(detail.getByRole("heading", { name: /评测 #1/ })).toBeVisible();
  await expect(detail.getByRole("tab", { name: "检查与依赖" })).toHaveCount(0);
  await detail.getByRole("button", { name: "取消执行" }).click();
  await page.getByLabel("取消原因").fill("停止第一组");
  await page.getByRole("button", { name: "确认取消执行" }).click();
  await expect(detail.getByText("已关闭", { exact: true })).toBeVisible();
  await detail.getByRole("link", { name: "查看来源评测" }).click();
  await expect(detail.getByText("已取消", { exact: true })).toBeVisible();
  await expect(detail.getByText("待执行", { exact: true })).toBeVisible();
  await detail.getByText("查看共同输入与纠正记录").click();
  await expect(detail.getByText(ev.initial_digest)).toBeVisible();
  await expect(detail.getByText(/使用 git rev-parse HEAD 核对/)).toBeVisible();
  expect(
    await page.evaluate(
      () => document.documentElement.scrollWidth <= innerWidth,
    ),
  ).toBe(true);
  await page.screenshot({
    path: info.outputPath("evaluation.png"),
    fullPage: true,
  });
});

test("打开取消窗口后，下一次执行保留在队列中", async ({ page }) => {
  const project = await workspace(page);
  const task = await createTask(page, "检查交接中的取消操作");
  const base = `/api/v1/projects/${project}`;
  const path = `${base}/tasks/${task}`;
  const latest = async () => {
    const response = await page.request.get(path);
    expect(response.ok()).toBeTruthy();
    return response.json();
  };
  await page.getByRole("button", { name: "交给 Agent" }).click();
  await page.getByRole("button", { name: "确认分派" }).click();
  await page.getByRole("button", { name: "取消执行" }).click();
  const dialog = page.getByRole("dialog", { name: "取消执行" });
  await dialog.getByLabel("取消原因").fill("只取消第一轮");
  const first = (await latest()).runs[0];
  const stopped = await page.request.post(`${base}/runs/${first.id}/cancel`, {
    data: { reason: "撤销先前分派" },
  });
  expect(stopped.ok()).toBeTruthy();
  const next = await page.request.post(path + "/runs", {
    data: {
      agent: "second-worker",
      expected_version: (await latest()).task.version,
    },
  });
  expect(next.status()).toBe(201);
  const replacement = await next.json();
  await expect(page.getByText(/second-worker · 排队中/)).toBeVisible({
    timeout: 12000,
  });
  await dialog.getByRole("button", { name: "确认取消执行" }).click();
  await expect(
    dialog.getByText("执行轮次已变更，请关闭窗口并核对最新记录。"),
  ).toBeVisible();
  const current = (await latest()).runs[0];
  expect(current.id).toBe(replacement.id);
  expect(current.state).toBe("queued");
});

test("执行期间保留人工检查并提示锁定原因", async ({ page }) => {
  test.setTimeout(60000);
  const project = await workspace(page);
  const id = await createTask(page, "验证已确认的交付条件");
  const base = `/api/v1/projects/${project}`;
  const detail = page.getByRole("article", { name: "任务详情" });
  await detail.getByRole("tab", { name: /检查与依赖/ }).click();
  await detail.getByRole("textbox", { name: "检查项" }).fill("核对提交编号");
  await detail.getByRole("button", { name: "添加", exact: true }).click();
  const check = detail.getByRole("checkbox", { name: "核对提交编号" });
  await check.click();
  await expect(check).toBeChecked();
  await detail.getByRole("button", { name: "交给 Agent" }).click();
  await page.getByRole("button", { name: "确认分派" }).click();
  await expect(detail.getByRole("button", { name: "取消执行" })).toBeVisible();
  const claimed = await page.request.post(base + "/runs/claim", {
    data: { agent: "codex" },
  });
  expect(claimed.status()).toBe(200);
  const claim = await claimed.json();
  expect(claim.run.task_id).toBe(id);
  await expect(detail.getByText(/执行期间检查项已锁定/)).toBeVisible({
    timeout: 12000,
  });
  await expect(check).toBeChecked();
  await expect(check).toBeDisabled();
  await expect(
    detail.getByRole("button", { name: "添加", exact: true }),
  ).toHaveCount(0);
  await detail.getByRole("tab", { name: "验收", exact: true }).click();
  await expect(detail.getByText(/执行期间仅当前执行端可复验/)).toBeVisible();
  await expect(detail.getByRole("button", { name: "执行验收" })).toHaveCount(0);
  await detail.getByRole("button", { name: "取消执行" }).click();
  await page.getByLabel("取消原因").fill("切换至人工确认");
  await page.getByRole("button", { name: "确认取消执行" }).click();
  await expect(detail.getByRole("button", { name: "执行验收" })).toBeVisible();
  await detail.getByRole("tab", { name: /检查与依赖/ }).click();
  await expect(check).toBeChecked();
  await expect(check).toBeEnabled();
});

test("引用知识时核对版本，归档后保留原文并允许撤回", async ({ page }, info) => {
  test.setTimeout(90000);
  const project = await workspace(page);
  const task = await createTask(page, "核实发布版本");
  const api = `/api/v1/projects/${project}`;
  const create = async (path, data) => {
    const response = await page.request.post(api + path, { data });
    expect(response.status()).toBe(201);
    return response.json();
  };
  const source = await create("/tasks", { title: "复验流程" });
  const entry = await create("/knowledge", {
    title: "发布文件格式",
    body: "写入版本号。",
    source_task_id: source.id,
  });
  await create("/knowledge", { title: "日志格式", body: "记录日期。" });
  const patch = async (data) => {
    const response = await page.request.patch(api + "/knowledge/" + entry.id, {
      data,
    });
    expect(response.ok()).toBe(true);
  };
  const refs = page.getByRole("region", { name: "任务引用的知识" });
  const open = refs.getByRole("button", { name: "引用知识", exact: true });
  await open.click();
  const picker = page.getByRole("dialog", { name: "引用知识", exact: true });
  await expect(picker.getByRole("button", { name: /日志格式/ })).toBeVisible();
  await expect(picker).toHaveCSS("opacity", "1");
  await page.screenshot({
    path: info.outputPath("select-knowledge.png"),
    fullPage: true,
  });
  await picker.getByLabel("搜索知识").fill("发布文件");
  await expect(picker.getByRole("button", { name: /日志格式/ })).toHaveCount(0);
  await picker.getByRole("button", { name: /发布文件格式.*第 1 版/ }).click();
  await expect(picker.getByText(entry.body, { exact: true })).toBeVisible();
  const body = "在项目根目录保存完整 Git 提交编号。保留末尾换行。";
  await patch({ expected_version: 1, body });
  await picker.getByRole("button", { name: "确认引用" }).click();
  await expect(picker.getByRole("alert")).toContainText("请重新核对正文");
  await picker.getByRole("button", { name: "重新选择" }).click();
  await picker.getByRole("button", { name: /发布文件格式.*第 2 版/ }).click();
  await expect(picker.getByText(body, { exact: true })).toBeVisible();
  await expect(picker.getByRole("link", { name: "来源任务" })).toHaveAttribute(
    "href",
    `/projects/${project}/tasks/${source.id}`,
  );
  await picker.getByRole("button", { name: "确认引用" }).click();
  const pinned = refs.getByRole("button", { name: /发布文件格式.*第 2 版/ });
  await expect(pinned).toBeVisible();
  await patch({
    expected_version: 2,
    archived: true,
    title: "新版格式",
    body: "仅保存简短编号。",
  });
  await page.reload();
  await expect(pinned).toBeVisible();
  await page.screenshot({
    path: info.outputPath("task-knowledge.png"),
    fullPage: true,
  });
  await pinned.click();
  const read = page.getByRole("dialog", { name: "已引用的知识" });
  await expect(read.getByText(body, { exact: true })).toBeVisible();
  await expect(
    read.getByRole("link", { name: "查看知识条目" }),
  ).toHaveAttribute("href", `/projects/${project}/knowledge/${entry.id}`);
  await expect(read.getByRole("link", { name: "来源任务" })).toHaveAttribute(
    "href",
    `/projects/${project}/tasks/${source.id}`,
  );
  expect(
    await page.evaluate(
      () => document.documentElement.scrollWidth <= innerWidth,
    ),
  ).toBe(true);
  await expect(read).toHaveCSS("opacity", "1");
  await page.screenshot({
    path: info.outputPath("read-version.png"),
    fullPage: true,
  });
  await read.getByRole("link", { name: "查看知识条目" }).click();
  await expect(page.getByRole("heading", { name: "新版格式" })).toBeVisible();
  await expect(page.getByText("已归档", { exact: true })).toBeVisible();
  await page.goBack();
  await page.getByRole("button", { name: "交给 Agent" }).click();
  await page.getByRole("button", { name: "确认分派" }).click();
  await expect(open).toHaveCount(0);
  await pinned.click();
  await expect(read.getByText(body, { exact: true })).toBeVisible();
  await expect(read.getByRole("button", { name: "移除引用" })).toHaveCount(0);
  await read.getByRole("link", { name: "来源任务" }).click();
  await expect(page.getByRole("heading", { name: source.title })).toBeVisible();
  await page.goBack();
  await page.getByRole("button", { name: "取消执行" }).click();
  await page.getByLabel("取消原因").fill("调整交付约定");
  await page.getByRole("button", { name: "确认取消执行" }).click();
  await expect(open).toBeVisible();
  await pinned.click();
  await read.getByRole("button", { name: "移除引用" }).click();
  await page.getByRole("button", { name: "确认移除" }).click();
  await expect(pinned).toHaveCount(0);
  const result = await page.request.get(api + "/tasks/" + task);
  expect((await result.json()).knowledge).toEqual([]);
  await open.click();
  await expect(picker.getByRole("button", { name: /日志格式/ })).toBeVisible();
  await expect(picker.getByRole("button", { name: /新版格式/ })).toHaveCount(0);
});

test("复查卡片展示待答复的决策和实际失败原因", async ({ page }, info) => {
  test.setTimeout(60000);
  const project = await workspace(page);
  const root = `/api/v1/projects/${project}`;
  const post = async (path, data) => {
    const response = await page.request.post(root + path, { data });
    expect(response.ok(), await response.text()).toBeTruthy();
    return response.json();
  };
  const goal = await post("/goals", {
    title: "复查预览站点",
    outcome: "项目中存在可发布的版本",
  });
  const agent = "reviewer";
  const plan = await page.request.patch(root + "/goals/" + goal.id, {
    data: {
      expected_version: goal.version,
      review_plan: { agent, minutes: 30 },
    },
  });
  expect(plan.ok(), await plan.text()).toBeTruthy();
  const url = `/projects/${project}/goals/${goal.id}`;
  await page.goto(url);
  const card = page.getByRole("region", { name: "定期复查" });
  const source = card.getByRole("link", { name: /第 1 次复查/ });
  await expect(source).toBeVisible({ timeout: 12000 });
  await expect(card.getByText("排队中")).toBeVisible();
  const claim = await post("/runs/claim", { agent });
  const report = (claim, event) =>
    post("/runs/" + claim.run.id + "/events", {
      lease_token: claim.lease_token,
      replay_key: randomUUID(),
      ...event,
    });
  await report(claim, {
    kind: "decision",
    summary: "确认发布渠道",
    detail: "检查哪个站点？",
    recipient_id: claim.run.requested_by,
  });
  await expect(card.getByText("等待决策")).toBeVisible({ timeout: 10000 });
  await expect(card).toContainText("确认发布渠道");
  await expect(card.getByText("排队中")).toHaveCount(0);
  await source.click();
  await expect(page).toHaveURL(new RegExp(claim.run.task_id + "$"));
  await page.getByLabel("答复内容").fill("检查预览站点");
  await page.getByRole("button", { name: "提交答复" }).click();
  await expect(page.getByLabel("答复内容")).toHaveCount(0);
  await page.goto(url);
  await expect(card.getByText("排队中")).toBeVisible();
  const resumed = await post("/runs/claim", { agent });
  expect(resumed.run.task_id).toBe(claim.run.task_id);
  const check = await page.request.get(root + "/sites/preview/versions");
  expect(check.status()).toBe(404);
  const reason = "预览站点的版本查询返回 HTTP " + check.status();
  await report(resumed, { kind: "fail", summary: reason });
  await expect(card.getByText("复查失败")).toBeVisible({ timeout: 10000 });
  await expect(card).toContainText(reason);
  await expect(card.getByText("等待决策")).toHaveCount(0);
  await expect(card.getByText("待处理")).toHaveCount(0);
  expect(
    await page.evaluate(
      () => document.documentElement.scrollWidth <= innerWidth,
    ),
  ).toBe(true);
  await page.screenshot({
    path: info.outputPath("review-failure.png"),
    animations: "disabled",
    fullPage: true,
  });
  await source.click();
  await expect(page).toHaveURL(new RegExp(claim.run.task_id + "$"));
  await expect(page.getByRole("tabpanel")).toContainText(reason);
});
