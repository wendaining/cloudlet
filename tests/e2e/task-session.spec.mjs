import { randomUUID } from "node:crypto";
import { test, expect } from "@playwright/test";
import { loadConfig } from "../../scripts/development/config.mjs";
import { capture } from "../../scripts/development/process.mjs";
import { login, navigate, signedIn } from "./navigation.mjs";

async function signIn(page, email, password) {
  await page.getByRole("textbox", { name: "邮箱" }).fill(email);
  await page.getByLabel("密码", { exact: true }).fill(password);
  await page.getByRole("button", { name: "登录", exact: true }).click();
  await signedIn(page);
}

async function signOut(page) {
  await navigate(page, "退出登录", "button");
  await expect(page).toHaveURL("/");
  await expect(page.getByRole("textbox", { name: "邮箱" })).toBeVisible();
}

async function createProject(page) {
  const res = await page.request.post("/api/v1/projects", {
    data: { name: "交接项目 " + randomUUID().slice(0, 8) },
  });
  expect(res.status()).toBe(201);
  const project = await res.json();
  const root = "/projects/" + project.id;
  async function task(title) {
    const result = await page.request.post(`/api/v1${root}/tasks`, {
      data: { title },
    });
    expect(result.status()).toBe(201);
    const item = await result.json();
    return { ...item, path: root + "/tasks/" + item.id };
  }
  return { root, project, task };
}

async function expectTask(page, task) {
  await expect(
    page
      .getByRole("article", { name: "任务详情" })
      .getByRole("heading", { name: task.title, exact: true }),
  ).toBeVisible();
  expect(new URL(page.url()).pathname).toBe(task.path);
}

test("重新登录恢复同一项目上次打开的任务并优先保留指定链接", async ({
  page,
}) => {
  test.setTimeout(90000);
  await page.emulateMedia({ reducedMotion: "reduce" });
  const config = await loadConfig();
  await login(page, config);
  const a = await createProject(page);
  const first = await a.task("查看此前交付物");
  const last = await a.task("核实最新发布");
  const b = await createProject(page);
  const independent = await b.task("处理独立项目");
  const signBackIn = () =>
    signIn(
      page,
      config.env.CLOUDLET_DEV_EMAIL,
      config.env.CLOUDLET_DEV_PASSWORD,
    );
  await page.goto(a.root);
  const link = page.getByRole("link", { name: /查看此前交付物/ });
  await link.focus();
  await link.press("Enter");
  await expectTask(page, first);
  await page.reload();
  await expectTask(page, first);
  await signOut(page);
  await signBackIn();
  await expectTask(page, first);
  await page.goto(independent.path);
  await expectTask(page, independent);
  await signOut(page);
  await signBackIn();
  await expectTask(page, independent);

  await page.goto(a.root);
  await expect(
    page.getByRole("heading", { name: "任务板", exact: true }),
  ).toBeVisible();
  await signOut(page);
  await signBackIn();
  await expectTask(page, first);

  await signOut(page);
  const explicit = last.path + "?mine=true";
  await page.goto(explicit);
  await signBackIn();
  await expectTask(page, last);
  expect(new URL(page.url()).search).toBe("?mine=true");
  await signOut(page);
  await signBackIn();
  await expectTask(page, last);
});

test("同一个标签页内隔离成员的任务，权限撤回后停止恢复", async ({ page }) => {
  test.setTimeout(90000);
  const config = await loadConfig();
  await login(page, config);
  const { root, task } = await createProject(page);
  const original = await task("所有者要复验的任务");
  const another = await task("观察者在查阅的任务");
  const email = "reviewer-" + randomUUID() + "@cloudlet.local";
  const password = randomUUID();
  await capture("go", ["run", "./cmd/admin", "seed-development"], {
    ...config.env,
    CLOUDLET_ENV: "development",
    CLOUDLET_DEV_EMAIL: email,
    CLOUDLET_DEV_PASSWORD: password,
  });
  const grant = await page.request.post("/api/v1" + root + "/members", {
    data: { email, role: "viewer" },
  });
  expect(grant.status()).toBe(200);
  const member = await grant.json();
  await page.goto(original.path);
  await expectTask(page, original);
  await signOut(page);
  await signIn(page, email, password);
  await expect(page).toHaveURL(root);
  await page.goto(another.path);
  await expectTask(page, another);
  await expect(page.getByRole("button", { name: "交给 Agent" })).toHaveCount(0);
  await signOut(page);
  await signIn(
    page,
    config.env.CLOUDLET_DEV_EMAIL,
    config.env.CLOUDLET_DEV_PASSWORD,
  );
  await expectTask(page, original);
  const revoke = await page.request.delete(
    `/api/v1${root}/members/${member.user_id}`,
  );
  expect(revoke.status()).toBe(204);
  await signOut(page);
  const requests = [];
  page.on("request", (request) => {
    if (new URL(request.url()).pathname.startsWith("/api/v1" + root + "/tasks"))
      requests.push(request.url());
  });
  await signIn(page, email, password);
  await expect(page).toHaveURL("/projects");
  await expect(page.getByText(another.title, { exact: true })).toHaveCount(0);
  expect(requests).toEqual([]);
  await page.goto(another.path);
  await expect(page.getByText("项目不存在或没有访问权限")).toBeVisible();
  await expect(page.getByText(another.title, { exact: true })).toHaveCount(0);
});

test("失效的任务编号可以返回任务板", async ({ page }) => {
  test.setTimeout(90000);
  const config = await loadConfig();
  await login(page, config);
  const signBackIn = () =>
    signIn(
      page,
      config.env.CLOUDLET_DEV_EMAIL,
      config.env.CLOUDLET_DEV_PASSWORD,
    );
  const a = await createProject(page);
  const item = await a.task("公开预览");
  const b = await createProject(page);
  const foreign = await b.task("独立项目的验收记录");
  await page.goto(item.path);
  await expectTask(page, item);
  await signOut(page);
  await page.goto(a.root + "/tasks/" + foreign.id);
  await signBackIn();
  await expect(page.getByText("任务板记录不存在或没有访问权限")).toBeVisible();
  await expect(page.getByText(foreign.title)).toHaveCount(0);
  await page.getByRole("link", { name: "返回任务板", exact: true }).click();
  await expect(page).toHaveURL(a.root);
  await signOut(page);
  await signBackIn();
  await expectTask(page, item);

  // A saved task can become invalid for this project. Use a real task from
  // a different project and let the management service check its ownership.
  const session = await page.request.get("/api/v1/auth/session");
  expect(session.ok()).toBe(true);
  const { user } = await session.json();
  const key = `cloudlet.task.${user.id}.${a.project.id}`;
  await signOut(page);
  await page.evaluate(({ key, id }) => sessionStorage.setItem(key, id), {
    key,
    id: foreign.id,
  });
  await signBackIn();
  await expect(page.getByText("任务板记录不存在或没有访问权限")).toBeVisible();
  await expect(page.getByText(foreign.title)).toHaveCount(0);
  await page.getByRole("link", { name: "返回任务板", exact: true }).click();
  await expect(page).toHaveURL(a.root);
  await signOut(page);
  await signBackIn();
  await expect(page).toHaveURL(a.root);
});
