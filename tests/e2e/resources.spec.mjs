import { randomUUID } from "node:crypto";
import { execFileSync } from "node:child_process";
import { readFile } from "node:fs/promises";
import { test, expect } from "@playwright/test";
import { loadConfig } from "../../scripts/development/config.mjs";
import { login, navigate, openTool } from "./navigation.mjs";

async function workspace(page) {
  const config = await loadConfig();
  await login(page, config);
  await navigate(page, "全部项目");
  const suffix = randomUUID().slice(0, 10);
  await page
    .getByRole("textbox", { name: "项目名称" })
    .fill("资源检查 " + suffix);
  await page.getByRole("button", { name: "创建项目", exact: true }).click();
  await openTool(page, "运行资源");
  await expect(page.getByText("还没有运行资源")).toBeVisible();
  const project = new URL(page.url()).pathname.split("/")[2];
  const root = "/api/v1/projects/" + project;
  async function create(path, data) {
    const res = await page.request.post(root + path, {
      headers: { "Idempotency-Key": randomUUID() },
      data,
      timeout: 90000,
    });
    expect(res.status(), await res.text()).toBe(201);
    return res.json();
  }
  return { root, project, suffix, create, config };
}

test("核对容器实际状态、筛选和活动执行", async ({ page }) => {
  test.setTimeout(135000);
  const { root, project, suffix, create } = await workspace(page);
  const name = "storage-" + suffix;
  const { container_http: image } = JSON.parse(
    await readFile("configs/images.json", "utf8"),
  );
  const container = await create("/containers", {
    name,
    image,
    hostname: name + ".localhost",
    port: 8080,
    user: "101:101",
    cpu_millis: 500,
    memory_bytes: 134217728,
  });
  const id = container.docker_container_id;
  const docker = (...args) =>
    execFileSync("docker", args, { encoding: "utf8" });
  const [actual] = JSON.parse(docker("inspect", id));
  expect(actual.Config.Labels["io.cloudlet.project"]).toBe(project);
  expect(actual.Config.Labels["io.cloudlet.resource"]).toBe(container.id);
  const resource = page.getByRole("article", { name, exact: true });
  const refresh = () => page.getByRole("button", { name: "刷新状态" }).click();
  try {
    await refresh();
    await expect(resource.getByText("运行中", { exact: true })).toBeVisible();
    docker("pause", id);
    try {
      await refresh();
      await expect(resource.getByText("已暂停", { exact: true })).toBeVisible();
      await resource.getByRole("button", { expanded: false }).click();
      await expect(
        resource.getByText(container.execution_id, { exact: true }),
      ).toBeVisible();
      await expect(
        resource.getByText(container.operation_id, { exact: true }),
      ).toBeVisible();
      await expect(
        resource.getByText("提供服务", { exact: true }),
      ).toBeVisible();
      await expect(resource.getByText(/运行状态异常/)).toBeVisible();
      await page.reload();
      await expect(resource.getByText(/运行状态异常/)).toBeVisible();
      const filter = page.getByRole("checkbox", { name: "只看异常" });
      await filter.click();
      await expect(filter).toBeChecked();
      await expect(page).toHaveURL(/attention=true/);
      await expect(resource).toBeVisible();
    } finally {
      docker("unpause", id);
    }
    await refresh();
    await expect(page.getByText("没有符合条件的资源")).toBeVisible();
    await page.getByRole("button", { name: "清除筛选" }).click();
    await expect(resource.getByText("运行中", { exact: true })).toBeVisible();
    await page.getByLabel("搜索运行资源").fill("unrelated");
    await expect(resource).toHaveCount(0);
    await page.getByLabel("搜索运行资源").fill(name);
    await expect(resource).toBeVisible();
    expect(
      await page.evaluate(
        () => document.documentElement.scrollWidth <= innerWidth,
      ),
    ).toBeTruthy();
  } finally {
    const response = await page.request.delete(
      root + "/containers/" + container.id,
      { headers: { "Idempotency-Key": randomUUID() } },
    );
    expect(response.status()).toBe(204);
  }
});
