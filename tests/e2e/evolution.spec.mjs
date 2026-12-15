import { test, expect } from "@playwright/test";
import { execFileSync } from "node:child_process";
import { randomUUID } from "node:crypto";
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { once } from "node:events";
import { createServer } from "node:http";
import os from "node:os";
import path from "node:path";
import { loadConfig } from "../../scripts/development/config.mjs";
import { capture } from "../../scripts/development/process.mjs";
import { login, navigate } from "./navigation.mjs";

async function localRepository() {
  const repo = mkdtempSync(path.join(os.tmpdir(), "cloudlet-evolution-"));
  const work = path.join(repo, "source");
  const bare = path.join(repo, "router.git");
  const git = (...args) =>
    execFileSync("git", args, {
      cwd: repo,
      encoding: "utf8",
      env: {
        ...process.env,
        GIT_AUTHOR_NAME: "Cloudlet",
        GIT_AUTHOR_EMAIL: "e2e@cloudlet.local",
        GIT_COMMITTER_NAME: "Cloudlet",
        GIT_COMMITTER_EMAIL: "e2e@cloudlet.local",
      },
    }).trim();
  git("init", "-q", "-b", "main", work);
  const commits = [];
  const commit = (title, name, body) => {
    writeFileSync(path.join(work, name), body);
    git("-C", work, "add", name);
    git("-C", work, "-c", "commit.gpgsign=false", "commit", "-qm", title);
    commits.push(git("-C", work, "rev-parse", "HEAD"));
  };
  commit(
    "feat(router): 提供健康检查路径",
    "router.mjs",
    'export function route(path) { return path === "/health" ? 200 : 404 }\n',
  );
  commit(
    "test(router): 覆盖未知路径与健康检查",
    "router.test.mjs",
    'import assert from "node:assert/strict"\nimport test from "node:test"\nimport {route} from "./router.mjs"\n' +
      'test("health route",()=>assert.equal(route("/health"),200))\n' +
      'test("unknown route",()=>assert.equal(route("/admin"),404))\n',
  );
  commit(
    "feat(router): 支持带查询参数的请求",
    "router.mjs",
    'export function route(path) { return new URL(path, "https://example.test").pathname === "/health" ? 200 : 404 }\n',
  );
  const paths = [
    "/health?",
    "/health?a",
    "/health?a=1&b=2",
    "/health?a=1",
    "/health?alert=false",
    "/health?lang=zh",
  ];
  for (const [i, route] of paths.entries()) {
    const filename = `query-${i}.txt`;
    writeFileSync(path.join(work, filename), route + "\n");
    git("-C", work, "add", filename);
  }
  git(
    "-C",
    work,
    "-c",
    "commit.gpgsign=false",
    "commit",
    "-qm",
    "docs(router): 列出查询参数的使用示例",
  );
  commit(
    "test(router): 验证查询参数不会影响匹配",
    "router.test.mjs",
    readFileSync(path.join(work, "router.test.mjs"), "utf8") +
      'test("query string",()=>assert.equal(route("/health?detail=1"),200))\n',
  );
  git("clone", "-q", "--bare", work, bare);
  git("--git-dir=" + bare, "update-server-info");
  const server = createServer((req, res) => {
    const url = new URL(req.url, "http://127.0.0.1");
    const filename = path.resolve(bare, "." + url.pathname);
    if (req.method !== "GET" || !filename.startsWith(bare + path.sep))
      return res.writeHead(403).end();
    try {
      const file = readFileSync(filename);
      res.writeHead(200).end(file);
    } catch (error) {
      if (["ENOENT", "EISDIR"].includes(error.code))
        return res.writeHead(404).end();
      throw error;
    }
  });
  server.listen(0, "127.0.0.1");
  await once(server, "listening");
  return {
    repoURL: `http://127.0.0.1:${server.address().port}/`,
    commits,
    async close() {
      await new Promise((resolve, reject) =>
        server.close((error) => (error ? reject(error) : resolve())),
      );
      rmSync(repo, { recursive: true, force: true });
    },
  };
}

function mcpSession(api, request) {
  let id = 0;
  async function invoke(method, params) {
    const result = await request.post(api + "/mcp", {
      headers: { Accept: "application/json, text/event-stream" },
      data: { jsonrpc: "2.0", id: ++id, method, params },
      timeout: 95000,
    });
    expect(result.status(), await result.text()).toBe(200);
    const body = await result.json();
    expect(body.error).toBeUndefined();
    expect(body.result.isError, JSON.stringify(body.result.content)).not.toBe(
      true,
    );
    return body.result.structuredContent;
  }
  return {
    init: () =>
      invoke("initialize", {
        protocolVersion: "2025-03-26",
        capabilities: {},
        clientInfo: { name: "cloudlet-e2e", version: "1.0" },
      }),
    call: (name, args) => invoke("tools/call", { name, arguments: args }),
  };
}

async function writeAnalysis(api, request, project_id, repo) {
  const mcp = mcpSession(api, request);
  await mcp.init();
  const run = await mcp.call("create_evolution_run", {
    project_id,
    title: "健康检查路由的演化",
    repo_url: repo.repoURL,
    feature_query: "路由如何处理查询参数？",
    default_verify_command: ["node", "--test", "router.test.mjs"],
  });
  expect(run.source).toBe("mcp");
  const ids = { project_id, run_id: run.id };
  const history = await mcp.call("search_evolution_history", {
    ...ids,
    query: "提供健康检查",
  });
  expect(history.entries.map((e) => e.commit_sha)).toEqual([repo.commits[0]]);
  const original = await mcp.call("checkout_evolution_commit", {
    ...ids,
    commit_ref: repo.commits[0],
  });
  expect(original.state).toBe("active");
  const inspected = await mcp.call("inspect_evolution_commit", {
    ...ids,
    commit_ref: repo.commits[2],
    base_ref: repo.commits[0],
    path: "router.mjs",
  });
  expect(inspected.content).toContain("new URL(path");
  const verified = await mcp.call("verify_evolution_commit", {
    ...ids,
    commit_ref: repo.commits[3],
  });
  expect(verified.status).toBe("passed");
  expect(verified.output).toContain("query string");
  const mapping = [
    ["basic", "minimal_intro", "最初只允许精确匹配 /health。"],
    ["basic", "evolution", "检查已知路径和未知路径的状态码。"],
    ["query", "evolution", "使用 URL 读取路径，忽略查询参数。"],
    ["query", "current", "对包含查询参数的健康检查请求执行回归测试。"],
  ];
  const record = await mcp.call("save_evolution_graph", {
    ...ids,
    summary: "从精确匹配到按路径解析，健康检查开始支持带查询参数的请求。",
    stages: [
      {
        stage_key: "basic",
        title: "最初的路由",
        goal: "提供健康检查端点",
        summary: "匹配健康检查路径，其他路径返回 404。",
      },
      {
        stage_key: "query",
        title: "兼容查询参数",
        goal: "按路径匹配请求",
        summary: "提取请求路径并用回归测试验证含查询参数的请求。",
      },
    ],
    commits: mapping.map(([stage_key, role, change_summary], i) => ({
      stage_key,
      role,
      change_summary,
      commit_ref: repo.commits[i],
    })),
  });
  expect(record.commits.map((c) => c.commit_sha)).toEqual(repo.commits);
  return record;
}

test("从 Git 和 MCP 创建功能演化记录，联动阶段、提交和验证证据", async ({
  page,
  browser,
}, info) => {
  test.setTimeout(180000);
  const config = await loadConfig();
  const repo = await localRepository();
  const errors = [];
  page.on("pageerror", (error) => errors.push(error.message));
  page.on("console", (message) => {
    if (message.type() === "error" && message.text().includes("same key"))
      errors.push(message.text());
  });
  try {
    await login(page, config);
    await navigate(page, "全部项目");
    await page
      .getByRole("textbox", { name: "项目名称" })
      .fill("演化验收 " + randomUUID().slice(0, 8));
    await page.getByRole("button", { name: "创建项目", exact: true }).click();
    await expect(page.locator("header h1")).toHaveText("任务板");
    const projectID = new URL(page.url()).pathname.split("/")[2];
    const root = `/projects/${projectID}/evolution`;
    await navigate(page, "功能演化");
    const guide = page.getByRole("button", { name: "MCP 指引" });
    await expect(page.getByText("这里还没有分析记录")).toBeVisible();
    await guide.click();
    const dialog = page.getByRole("dialog");
    await expect(dialog).toContainText("create_evolution_run");
    await page.keyboard.press("Escape");
    await expect(dialog).toHaveCount(0);
    const { run, commits } = await writeAnalysis(
      config.api,
      page.request,
      projectID,
      repo,
    );
    await page.getByRole("button", { name: "刷新分析" }).click();
    const graph = page.getByRole("region", { name: "双轨演化图" });
    await expect(graph).toBeVisible();
    expect(errors).toEqual([]);
    await expect(page.getByTestId("evolution-run-meta")).toContainText("MCP");
    const stage = page.getByTestId("evolution-stage-query");
    const current = page.getByTestId(
      "evolution-commit-" + commits[3].short_sha,
    );
    const previous = page.getByTestId(
      "evolution-commit-" + commits[2].short_sha,
    );
    const panel = page.getByTestId("evolution-detail-panel");
    await expect(panel).toHaveCount(0);
    const canvasBox = await page
      .getByTestId("evolution-links-svg")
      .boundingBox();
    const commitBox = await current.boundingBox();
    expect(canvasBox.x + canvasBox.width).toBeGreaterThanOrEqual(
      commitBox.x + commitBox.width,
    );
    await stage.click();
    await expect(page).toHaveURL(new RegExp(`run=${run.id}&stage=query`));
    await expect(stage).toHaveAttribute("aria-pressed", "true");
    await expect(previous).toHaveAttribute("data-highlighted", "true");
    await expect(current).toHaveAttribute("data-highlighted", "true");
    await expect(
      page.getByTestId("evolution-commit-" + commits[1].short_sha),
    ).toHaveAttribute("data-highlighted", "false");
    await expect(panel).toContainText("按路径匹配请求");
    await expect(panel).toContainText("区间累计");
    const refreshAnalysis = async () => {
      const updated = page.waitForResponse(
        (response) =>
          response.url().endsWith(`/evolutions/${run.id}`) && response.ok(),
      );
      await page.getByRole("button", { name: "刷新分析" }).click();
      await (await updated).finished();
    };
    await refreshAnalysis();
    await expect(stage).toHaveAttribute("aria-pressed", "true");
    await expect(panel).toContainText("第 2 阶段");
    await page.screenshot({
      path: info.outputPath("stage.png"),
      fullPage: true,
    });
    await stage.press("ArrowDown");
    await expect(previous).toBeFocused();
    await previous.press("ArrowRight");
    await expect(current).toBeFocused();
    await current.press("Enter");
    await expect(page).toHaveURL(new RegExp("commit=" + repo.commits[3]));
    await expect(
      page.getByTestId("evolution-link-query-" + commits[3].short_sha),
    ).toHaveAttribute("data-highlighted", "true");
    await expect(panel).toContainText("query string");
    await expect(panel).toContainText("退出码 0");
    await expect(panel).toContainText("相较上一个选定版本");
    await expect(panel).toContainText(commits[2].short_sha);
    await expect(panel).toContainText("变更文件（7）");
    await refreshAnalysis();
    await expect(current).toHaveAttribute("aria-pressed", "true");
    await expect(panel).toContainText(commits[2].short_sha);
    const files = panel.getByRole("list", { name: "变更文件" });
    await expect(files.getByRole("listitem")).toHaveCount(5);
    await panel.getByRole("button", { name: "展开其余 2 个文件" }).click();
    await expect(files.getByRole("listitem")).toHaveCount(7);
    await panel.getByRole("button", { name: "收起文件" }).click();
    await expect(files.getByRole("listitem")).toHaveCount(5);
    if (page.viewportSize().width < 900) {
      const verification = await panel
        .getByRole("heading", { name: /隔离验证/ })
        .boundingBox();
      const fileHeading = await panel
        .getByRole("heading", { name: /变更文件/ })
        .boundingBox();
      expect(verification.y).toBeLessThan(fileHeading.y);
    }
    await expect(panel).toContainText(repo.commits[3]);
    await expect(panel).toContainText("兼容查询参数");
    await page.reload();
    await expect(panel).toContainText("query string");
    const hash = current.locator("code");
    expect(
      await hash.evaluate(
        (el) =>
          el.getBoundingClientRect().height /
          parseFloat(getComputedStyle(el).lineHeight),
      ),
    ).toBeLessThan(1.5);
    await page.screenshot({
      path: info.outputPath("commit.png"),
      fullPage: true,
    });
    expect(
      await page.evaluate(
        () => document.documentElement.scrollWidth <= innerWidth,
      ),
    ).toBe(true);
    await panel.getByRole("button", { name: "兼容查询参数" }).click();
    await expect(panel).toContainText("按路径匹配请求");
    await panel.getByRole("button", { name: /支持带查询参数的请求/ }).click();
    await expect(panel).toContainText(repo.commits[2]);
    await expect(panel).toContainText("尚未验证");
    await expect(panel).toContainText(commits[1].short_sha);
    await page.getByTestId("evolution-commit-" + commits[0].short_sha).click();
    await expect(panel).toContainText("根提交");
    await page.getByRole("button", { name: "收起详情" }).click();
    await expect(panel).toHaveCount(0);
    await guide.click();
    await expect(dialog).toContainText(run.id);
    await expect(dialog).toContainText("save_evolution_graph");
    await expect(dialog).toContainText("router.test.mjs");
    await page.keyboard.press("Escape");

    await page.getByRole("button", { name: "清理工作区" }).click();
    await page.getByRole("button", { name: "确认清理" }).click();
    await expect(page.getByRole("status")).toContainText("已清理");
    const checked = await page.request.get(
      `/api/v1/projects/${projectID}/evolutions/${run.id}`,
    );
    const detail = await checked.json();
    expect(detail.run.active_checkout_count).toBe(0);
    expect(detail.verifications[0].exit_code).toBe(0);
    await page.goto(root + "?run=" + run.id + "&stage=missing");
    await expect(page.getByRole("alert")).toContainText("不在这份分析中");
    await expect(panel).toHaveCount(0);

    await page.getByRole("button", { name: "新建分析" }).click();
    await dialog.getByLabel("分析名称").fill("检查路由输入");
    await dialog.getByLabel("Git 仓库地址").fill(repo.repoURL);
    await dialog.getByLabel("关注的功能").fill("健康检查");
    await dialog.getByLabel("默认验证命令").fill("node --test");
    await dialog.getByRole("button", { name: "创建分析" }).click();
    await expect(dialog).toContainText("请使用 JSON 数组");
    await dialog.getByLabel("默认验证命令").fill('["node","--test"]');
    await dialog.getByRole("button", { name: "创建分析" }).click();
    await expect(page.getByRole("dialog", { name: "MCP 指引" })).toContainText(
      "健康检查",
    );
    await page.keyboard.press("Escape");
    await expect(page.getByTestId("evolution-run-meta")).toContainText("Web");
    await expect(page.getByText("等待分析结果")).toBeVisible();
    const newID = new URL(page.url()).searchParams.get("run");
    expect(newID).not.toBe(run.id);
    await page.goto(root + "?run=" + randomUUID());
    await expect(page.getByRole("alert")).toBeVisible();
    await expect(graph).toHaveCount(0);
    await page.getByRole("button", { name: "返回最新记录" }).click();
    await expect(
      page.getByRole("heading", { name: "检查路由输入" }),
    ).toBeVisible();

    const email = `evo-${randomUUID()}@cloudlet.local`;
    const password = randomUUID();
    await capture("go", ["run", "./cmd/admin", "seed-development"], {
      ...config.env,
      CLOUDLET_ENV: "development",
      CLOUDLET_DEV_EMAIL: email,
      CLOUDLET_DEV_PASSWORD: password,
    });
    await navigate(page, "项目工具");
    await page.getByRole("textbox", { name: "成员邮箱" }).fill(email);
    const role = page.getByRole("combobox", { name: "成员角色" });
    await role.click();
    await role.press("ArrowDown");
    await role.press("Enter");
    await page.getByRole("button", { name: "保存成员" }).click();
    await expect(
      page.getByRole("row", { name: new RegExp(email) }),
    ).toContainText("观察者");
    const viewer = await browser.newContext();
    try {
      const guest = await viewer.newPage();
      await login(guest, {
        env: { CLOUDLET_DEV_EMAIL: email, CLOUDLET_DEV_PASSWORD: password },
      });
      await guest.goto(root);
      await guest.getByTestId("evolution-run-select").click();
      await guest
        .locator(".ant-select-item-option")
        .filter({ hasText: run.title })
        .click();
      await expect(guest.getByTestId("dual-track-graph")).toBeVisible();
      await expect(guest.getByRole("button", { name: "新建分析" })).toHaveCount(
        0,
      );
      await expect(
        guest.getByRole("button", { name: "清理工作区" }),
      ).toHaveCount(0);
      await guest.getByRole("button", { name: "MCP 指引" }).click();
      await expect(guest.getByRole("dialog")).toContainText(
        "get_evolution_run",
      );
      await expect(guest.getByRole("dialog")).not.toContainText(
        "save_evolution_graph",
      );
    } finally {
      await viewer.close();
    }
    expect(errors).toEqual([]);
  } finally {
    await repo.close();
  }
});
