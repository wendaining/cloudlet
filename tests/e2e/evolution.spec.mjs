import { test, expect } from "@playwright/test";
import { execFileSync } from "node:child_process";
import { mkdtempSync, readFileSync, rmSync, statSync, writeFileSync } from "node:fs";
import http from "node:http";
import os from "node:os";
import path from "node:path";
import { loadConfig } from "../../scripts/development/config.mjs";
import { capture } from "../../scripts/development/process.mjs";

function createLocalHTTPGitRepo() {
  const tmpDir = mkdtempSync(path.join(os.tmpdir(), "cloudlet-evo-e2e-"));
  const workDir = path.join(tmpDir, "work");
  const bareDir = path.join(tmpDir, "repo.git");
  const gitEnv = {
    ...process.env,
    GIT_AUTHOR_NAME: "Cloudlet E2E",
    GIT_AUTHOR_EMAIL: "e2e@cloudlet.local",
    GIT_COMMITTER_NAME: "Cloudlet E2E",
    GIT_COMMITTER_EMAIL: "e2e@cloudlet.local",
  };
  const git = (args, cwd = tmpDir) =>
    execFileSync("git", args, { cwd, env: gitEnv, encoding: "utf8" }).trim();

  git(["init", "-b", "main", workDir]);
  writeFileSync(
    path.join(workDir, "router.sh"),
    "#!/bin/sh\necho minimal-router-ok\n",
    { mode: 0o755 },
  );
  git(["add", "router.sh"], workDir);
  git(["commit", "-m", "feat(router): minimal prototype"], workDir);
  const c1 = git(["rev-parse", "HEAD"], workDir);

  writeFileSync(
    path.join(workDir, "router.sh"),
    "#!/bin/sh\necho minimal-router-ok\necho validation-ok\n",
    { mode: 0o755 },
  );
  git(["add", "router.sh"], workDir);
  git(["commit", "-m", "fix(router): add input validation"], workDir);
  const c2 = git(["rev-parse", "HEAD"], workDir);

  writeFileSync(path.join(workDir, "README.md"), "# Router Feature\n");
  git(["add", "README.md"], workDir);
  git(["commit", "-m", "docs(router): document behavior"], workDir);
  const c3 = git(["rev-parse", "HEAD"], workDir);

  git(["clone", "--bare", workDir, bareDir]);
  git(["--git-dir=" + bareDir, "update-server-info"]);

  const server = http.createServer((req, res) => {
    const clean = (req.url || "/").split("?")[0].replace(/^\/+/, "");
    const target = path.resolve(bareDir, clean);
    if (!target.startsWith(bareDir + path.sep)) {
      res.writeHead(403).end();
      return;
    }
    try {
      const st = statSync(target);
      if (!st.isFile()) {
        res.writeHead(404).end();
        return;
      }
      res.writeHead(200);
      res.end(readFileSync(target));
    } catch {
      res.writeHead(404).end();
    }
  });

  return new Promise((resolve) => {
    server.listen(0, "127.0.0.1", () => {
      const addr = server.address();
      resolve({
        repoURL: `http://127.0.0.1:${addr.port}/`,
        commits: [c1, c2, c3],
        close: () =>
          new Promise((done) => {
            server.close(() => {
              rmSync(tmpDir, { recursive: true, force: true });
              done();
            });
          }),
      });
    });
  });
}

async function loginCookie(apiBase, email, password) {
  const res = await fetch(`${apiBase}/api/v1/auth/login`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ email, password }),
  });
  expect(res.status).toBe(200);
  const setCookie = res.headers.get("set-cookie") || "";
  const cookie = setCookie.split(";")[0];
  expect(cookie).toContain("=");
  return cookie;
}

async function callMCP(apiBase, cookie, id, method, params) {
  const res = await fetch(`${apiBase}/mcp`, {
    method: "POST",
    headers: {
      "Content-Type": "application/json",
      Accept: "application/json, text/event-stream",
      Cookie: cookie,
    },
    body: JSON.stringify({ jsonrpc: "2.0", id, method, params }),
  });
  expect(res.status).toBe(200);
  const payload = await res.json();
  expect(payload.error).toBeUndefined();
  if (method === "tools/call") {
    expect(payload.result?.isError).not.toBe(true);
    return payload.result?.structuredContent;
  }
  return payload.result;
}

test("MCP 直连写入双轨演化 DAG 并在独立前端页面联动展示与清理", async ({
  page,
  browser,
}) => {
  test.setTimeout(120_000);
  const config = await loadConfig();
  const gitRepo = await createLocalHTTPGitRepo();
  const projectName = `Evo E2E ${process.pid}-${Date.now()}`;
  const viewerEmail = `evo-viewer-${process.pid}-${Date.now()}@cloudlet.local`;
  const viewerPassword = "viewer-integration-password";

  try {
    await page.goto("/");
    await page
      .getByRole("textbox", { name: "邮箱" })
      .fill(config.env.CLOUDLET_DEV_EMAIL);
    await page
      .getByLabel("密码", { exact: true })
      .fill(config.env.CLOUDLET_DEV_PASSWORD);
    await page.getByRole("button", { name: "登录", exact: true }).click();
    await expect(page.getByRole("heading", { name: "环境概览" })).toBeVisible();
    await page.getByRole("button", { name: "进入项目控制台" }).click();
    await page.getByRole("textbox", { name: "项目名称" }).fill(projectName);
    await page.getByRole("button", { name: "创建项目", exact: true }).click();
    await expect(page.getByText("项目标识")).toBeVisible();

    const projectID = page.url().split("/projects/")[1];
    expect(projectID).toMatch(/^[0-9a-f-]{36}$/i);

    const cookie = await loginCookie(
      config.api,
      config.env.CLOUDLET_DEV_EMAIL,
      config.env.CLOUDLET_DEV_PASSWORD,
    );

    await callMCP(config.api, cookie, 1, "initialize", {
      protocolVersion: "2025-03-26",
      capabilities: {},
      clientInfo: { name: "e2e-mcp", version: "1.0.0" },
    });

    const createdRun = await callMCP(config.api, cookie, 2, "tools/call", {
      name: "create_evolution_run",
      arguments: {
        project_id: projectID,
        title: "MCP 路由演化拆解",
        repo_url: gitRepo.repoURL,
        feature_query: "router",
        default_verify_command: ["sh", "router.sh"],
      },
    });
    expect(createdRun.source).toBe("mcp");
    const runID = createdRun.id;

    const history = await callMCP(config.api, cookie, 3, "tools/call", {
      name: "search_evolution_history",
      arguments: { project_id: projectID, run_id: runID, query: "minimal" },
    });
    expect(history.entries).toHaveLength(1);
    expect(history.entries[0].commit_sha).toBe(gitRepo.commits[0]);

    await callMCP(config.api, cookie, 4, "tools/call", {
      name: "checkout_evolution_commit",
      arguments: {
        project_id: projectID,
        run_id: runID,
        commit_ref: gitRepo.commits[0],
      },
    });

    const inspected = await callMCP(config.api, cookie, 5, "tools/call", {
      name: "inspect_evolution_commit",
      arguments: {
        project_id: projectID,
        run_id: runID,
        commit_ref: gitRepo.commits[1],
        base_ref: gitRepo.commits[0],
        path: "router.sh",
      },
    });
    expect(inspected.content).toContain("+echo validation-ok");

    const verified = await callMCP(config.api, cookie, 6, "tools/call", {
      name: "verify_evolution_commit",
      arguments: {
        project_id: projectID,
        run_id: runID,
        commit_ref: gitRepo.commits[0],
      },
    });
    expect(verified.status).toBe("passed");

    await callMCP(config.api, cookie, 7, "tools/call", {
      name: "save_evolution_graph",
      arguments: {
        project_id: projectID,
        run_id: runID,
        summary: "从最小原型演化到边界校验与文档",
        stages: [
          {
            stage_key: "stage-minimal",
            title: "最小核心原型",
            summary: "引入最简路由主流程",
            goal: "跑通核心路径",
          },
          {
            stage_key: "stage-hardening",
            title: "校验与文档完善",
            summary: "增加输入校验与说明文档",
            goal: "提升可维护性",
          },
        ],
        commits: [
          {
            commit_ref: gitRepo.commits[0],
            stage_key: "stage-minimal",
            role: "minimal_intro",
            change_summary: "首次引入最小路由脚本",
          },
          {
            commit_ref: gitRepo.commits[1],
            stage_key: "stage-hardening",
            role: "evolution",
            change_summary: "新增输入校验逻辑",
          },
          {
            commit_ref: gitRepo.commits[2],
            stage_key: "stage-hardening",
            role: "current",
            change_summary: "补充文档说明",
          },
        ],
      },
    });

    const evoSection = page.getByTestId("evolution-section");
    await expect(evoSection).toBeVisible();
    await evoSection.getByRole("button", { name: "刷新" }).click();
    await expect(evoSection).toContainText("MCP 路由演化拆解");
    await evoSection.getByRole("link", { name: "MCP 路由演化拆解" }).click();
    await expect(page).toHaveURL(
      new RegExp(`/projects/${projectID}/evolution\\?run=${runID}$`),
    );

    await expect(page.getByTestId("evolution-run-meta")).toContainText("MCP");
    await expect(page.getByTestId("dual-track-graph")).toBeVisible();
    await expect(page.getByTestId("evolution-links-svg")).toBeVisible();
    await expect(page.getByTestId("evolution-stage-stage-minimal")).toBeVisible();
    await expect(
      page.getByTestId("evolution-stage-stage-hardening"),
    ).toBeVisible();
    // Detail panel starts collapsed for high information density
    await expect(page.getByTestId("evolution-detail-panel")).toHaveCount(0);

    // Verify SVG width covers the rightmost commit node (no clipped lines)
    const svgWidth = Number(
      await page.getByTestId("evolution-links-svg").getAttribute("width"),
    );
    const s3 = gitRepo.commits[2].slice(0, 7);
    const commitBox = await page
      .getByTestId(`evolution-commit-${s3}`)
      .boundingBox();
    const canvasBox = await page
      .getByTestId("evolution-links-svg")
      .boundingBox();
    expect(svgWidth).toBeGreaterThanOrEqual(680);
    expect(canvasBox.x + canvasBox.width).toBeGreaterThanOrEqual(
      commitBox.x + commitBox.width,
    );

    const s1 = gitRepo.commits[0].slice(0, 7);
    const s2 = gitRepo.commits[1].slice(0, 7);

    // Clicking stage expands detail and highlights mapped commits
    await page.getByTestId("evolution-stage-stage-hardening").click();
    await expect(page.getByTestId("evolution-detail-panel")).toBeVisible();
    await expect(page.getByTestId(`evolution-commit-${s2}`)).toHaveAttribute(
      "data-highlighted",
      "true",
    );
    await expect(page.getByTestId(`evolution-commit-${s3}`)).toHaveAttribute(
      "data-highlighted",
      "true",
    );
    await expect(page.getByTestId(`evolution-commit-${s1}`)).toHaveAttribute(
      "data-highlighted",
      "false",
    );

    // Clicking commit shows real verification output, and collapse button hides detail
    await page.getByTestId(`evolution-commit-${s1}`).click();
    await expect(page.getByTestId("evolution-detail-panel")).toContainText(
      "minimal-router-ok",
    );
    await page.getByRole("button", { name: "收起", exact: true }).click();
    await expect(page.getByTestId("evolution-detail-panel")).toHaveCount(0);

    // MCP guide modal opens on demand
    await page.getByRole("button", { name: "MCP 指引", exact: true }).click();
    await expect(page.getByText("create_evolution_run")).toBeVisible();
    await page.getByRole("button", { name: "关闭", exact: true }).last().click();

    // Cleanup active worktrees
    await page.getByRole("button", { name: /清理检出/ }).click();
    await expect(page.getByRole("status")).toContainText("已清理");
    await expect(page.getByRole("button", { name: "清理检出 (0)" })).toBeVisible();

    // Create a second run from Web UI
    await page.getByRole("button", { name: "新建任务", exact: true }).click();
    await page.getByLabel("任务标题").fill("Web 演化任务示例");
    await page.getByLabel("Git 仓库地址").fill(gitRepo.repoURL);
    await page.getByLabel("目标功能主题（可选）").fill("router");
    await page.getByRole("button", { name: "创建并克隆镜像" }).click();
    await expect(page.getByTestId("evolution-run-meta")).toContainText("Web");

    // Viewer can read dual-track graph but cannot create or cleanup
    await capture("go", ["run", "./cmd/admin", "seed-development"], {
      ...config.env,
      CLOUDLET_ENV: "development",
      CLOUDLET_DEV_EMAIL: viewerEmail,
      CLOUDLET_DEV_PASSWORD: viewerPassword,
    });
    await page.goto(`/projects/${projectID}`);
    await page.getByRole("textbox", { name: "成员邮箱" }).fill(viewerEmail);
    const role = page.getByRole("combobox", { name: "成员角色" });
    await role.click();
    await role.press("ArrowDown");
    await role.press("Enter");
    await page.getByRole("button", { name: "保存成员" }).click();
    await expect(
      page.getByRole("row", { name: new RegExp(viewerEmail) }),
    ).toContainText("观察者");

    const viewerContext = await browser.newContext();
    const viewerPage = await viewerContext.newPage();
    await viewerPage.goto("/");
    await viewerPage.getByRole("textbox", { name: "邮箱" }).fill(viewerEmail);
    await viewerPage.getByLabel("密码", { exact: true }).fill(viewerPassword);
    await viewerPage.getByRole("button", { name: "登录", exact: true }).click();
    await expect(
      viewerPage.getByRole("heading", { name: "环境概览" }),
    ).toBeVisible();
    await viewerPage.goto(`/projects/${projectID}/evolution`);
    await viewerPage.getByTestId("evolution-run-select").click();
    await viewerPage
      .locator(".ant-select-item-option")
      .filter({ hasText: "MCP 路由演化拆解" })
      .click();
    await expect(viewerPage.getByTestId("dual-track-graph")).toBeVisible();
    await expect(
      viewerPage.getByRole("button", { name: "新建任务", exact: true }),
    ).toHaveCount(0);
    await expect(
      viewerPage.getByRole("button", { name: /清理检出/ }),
    ).toHaveCount(0);
    await viewerContext.close();
  } finally {
    await gitRepo.close();
  }
});
