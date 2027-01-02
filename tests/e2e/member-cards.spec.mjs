import { test, expect } from "@playwright/test";
import { randomUUID } from "node:crypto";
import { loadConfig } from "../../scripts/development/config.mjs";
import { capture } from "../../scripts/development/process.mjs";
import { login } from "./navigation.mjs";

test("同一任务组的卡片由指定成员认领后再选择执行方式", async ({
  page,
  browser,
}) => {
  test.setTimeout(90000);
  const config = await loadConfig();
  await login(page, config);
  const id = randomUUID().slice(0, 8);
  const memberConfig = {
    env: {
      ...config.env,
      CLOUDLET_ENV: "development",
      CLOUDLET_DEV_EMAIL: "member-" + id + "@cloudlet.local",
      CLOUDLET_DEV_PASSWORD: randomUUID(),
    },
  };
  await capture(
    "go",
    ["run", "./cmd/admin", "seed-development"],
    memberConfig.env,
  );
  async function post(path, data) {
    const response = await page.request.post("/api/v1" + path, { data });
    expect(response.ok(), await response.text()).toBeTruthy();
    return response.json();
  }
  const project = await post("/projects", { name: "同组认领 " + id });
  const root = "/projects/" + project.id;
  const user = await post(root + "/members", {
    email: memberConfig.env.CLOUDLET_DEV_EMAIL,
    role: "developer",
  });
  const group = await post(root + "/plans", {
    request_id: randomUUID(),
    title: "协作投票",
    agents: ["mac"],
    max_parallel: 2,
    tasks: [
      { title: "审查投票结果", key: "verify", assignee_id: user.user_id },
    ],
  });
  const url = root + "?view=plans&plan=" + group.plan.id;
  await page.goto(url);
  await expect(page.getByText("待认领", { exact: true })).toBeVisible();
  await expect(page.getByRole("button", { name: "认领任务" })).toHaveCount(0);
  const other = await browser.newPage({
    baseURL: process.env.CLOUDLET_TEST_URL,
  });
  try {
    await login(other, memberConfig);
    await other.goto(url);
    await other.getByRole("button", { name: "认领任务" }).click();
    await expect(other.getByText("已认领", { exact: true })).toBeVisible();
    const result = await other.request.get(
      "/api/v1" + root + "/plans/" + group.plan.id,
    );
    expect(result.ok()).toBeTruthy();
    const node = (await result.json()).nodes[0];
    expect(node.accepted_at).toBeTruthy();
    expect(node.run).toBeUndefined();
    await other.getByText("审查投票结果", { exact: true }).click();
    await expect(
      other.getByRole("button", { name: "交给 Agent" }),
    ).toBeVisible();
  } finally {
    await other.close();
  }
});
