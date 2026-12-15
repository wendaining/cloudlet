import { zipSync, strToU8 } from "fflate";
import { signedIn, navigate, openTool } from "./navigation.mjs";
import { test, expect } from "@playwright/test";
import { loadConfig } from "../../scripts/development/config.mjs";

const projectName = (suffix) =>
  `站点验收 ${suffix} ${process.pid}-${Date.now()}`;

test(
  "控制台展示静态站点活动版本、域名并可打开公开页面",
  { timeout: 120_000 },
  async ({ page }) => {
    const config = await loadConfig();
    const pageErrors = [];
    page.on("pageerror", (error) => pageErrors.push(error.message));

    await page.goto("/");
    await page
      .getByRole("textbox", { name: "邮箱" })
      .fill(config.env.CLOUDLET_DEV_EMAIL);
    await page
      .getByLabel("密码", { exact: true })
      .fill(config.env.CLOUDLET_DEV_PASSWORD);
    await page.getByRole("button", { name: "登录", exact: true }).click();
    await signedIn(page);
    await navigate(page, "全部项目");

    await page
      .getByRole("textbox", { name: "项目名称" })
      .fill(projectName("有站点"));
    await page.getByRole("button", { name: "创建项目", exact: true }).click();
    await openTool(page, "站点");
    await expect(page.getByText("静态站点", { exact: true })).toBeVisible();

    const projectID = new URL(page.url()).pathname.split("/")[2];
    const siteHTML =
      '<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><title>Cloudlet E2E Site</title></head><body><h1>Cloudlet 静态站点验收</h1></body></html>';
    const archive = Buffer.from(zipSync({ "index.html": strToU8(siteHTML) }));

    const draftUpload = await page.request.post(
      `/api/v1/projects/${projectID}/sites/draft-site/versions`,
      {
        headers: { "Content-Type": "application/zip" },
        data: archive,
      },
    );
    expect(draftUpload.status()).toBe(201);

    const liveUpload = await page.request.post(
      `/api/v1/projects/${projectID}/sites/live-site/versions`,
      {
        headers: { "Content-Type": "application/zip" },
        data: archive,
      },
    );
    expect(liveUpload.status()).toBe(201);
    const liveVersion = await liveUpload.json();

    const hostname = `e2e-site-${process.pid}-${Date.now()}.localhost`;
    const publishResponse = await page.request.post(
      `/api/v1/projects/${projectID}/sites/live-site/versions/${liveVersion.id}/publish`,
      {
        data: { hostname },
      },
    );
    expect(publishResponse.status()).toBe(200);
    const publication = await publishResponse.json();
    expect(publication.hostname).toBe(hostname);
    expect(publication.version_id).toBe(liveVersion.id);

    await page.reload();
    const siteCard = page.locator(".ant-card").filter({
      has: page.getByText("静态站点", { exact: true }),
    });
    await expect(siteCard.getByRole("table")).toBeVisible();

    const draftRow = siteCard
      .getByRole("row")
      .filter({ hasText: "draft-site" });
    await expect(draftRow).toContainText("未发布");

    const liveRow = siteCard.getByRole("row").filter({ hasText: "live-site" });
    await expect(liveRow).toContainText("已发布");
    await expect(liveRow).toContainText(publication.version_id);
    await expect(liveRow).toContainText(publication.hostname);

    const publicLink = liveRow.getByRole("link", { name: publication.url });
    await expect(publicLink).toHaveAttribute("href", publication.url);
    const [popup] = await Promise.all([
      page.waitForEvent("popup"),
      publicLink.click(),
    ]);
    await popup.waitForLoadState("domcontentloaded");
    expect(popup.url()).toBe(publication.url);
    await expect(
      popup.getByRole("heading", { name: "Cloudlet 静态站点验收" }),
    ).toBeVisible();
    await popup.close();

    await page.getByRole("link", { name: "返回项目列表" }).click();
    await page
      .getByRole("textbox", { name: "项目名称" })
      .fill(projectName("空态"));
    await page.getByRole("button", { name: "创建项目", exact: true }).click();
    await openTool(page, "站点");
    await expect(page.getByText("静态站点", { exact: true })).toBeVisible();
    await expect(page.getByText("暂无静态站点")).toBeVisible();

    await page.evaluate(async () => {
      const response = await fetch("/api/v1/auth/logout", { method: "POST" });
      if (!response.ok) throw new Error(`logout returned ${response.status}`);
    });
    await page.reload();
    await expect(
      page.getByRole("button", { name: "登录", exact: true }),
    ).toBeVisible();
    await expect(page.getByText("静态站点", { exact: true })).toHaveCount(0);
    expect(pageErrors).toEqual([]);
  },
);
