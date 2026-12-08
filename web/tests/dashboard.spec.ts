import { expect, test, type Page } from "@playwright/test";

test.describe.configure({ mode: "serial" });
let page: Page;
// SHOTS=dir saves screenshots for a visual check.
const shot = async (name: string) => { if (process.env.SHOTS) await page.screenshot({ path: `${process.env.SHOTS}/${name}.png`, fullPage: true }); };

test.beforeAll(async ({ browser }) => { page = await browser.newPage(); });

test("login", async () => {
  await page.goto("/");
  await page.getByLabel("用户名").fill("lin");
  await page.getByLabel("密码").fill("wrong password!");
  await page.getByRole("button", { name: "登录" }).click();
  await expect(page.getByRole("alert")).toContainText("用户名或密码");
  await page.getByLabel("密码").fill("correct horse battery");
  await page.getByRole("button", { name: "登录" }).click();
  await expect(page.getByRole("heading", { name: "收件箱" })).toBeVisible();
  await expect(page.getByLabel("5 项待处理")).toBeVisible();
  await shot("1-inbox");
});

test("review a spec proposal against its base", async () => {
  const card = page.locator(".card", { hasText: "补充错误提示位置" });
  await card.getByRole("button", { name: "审阅" }).click();
  await expect(card.locator(".diff .add", { hasText: "错误提示放在字段下方" })).toBeVisible();
  await shot("2-proposal-diff");
  await card.getByRole("button", { name: "改一下再批准" }).click();
  const box = card.getByLabel("修改后的内容");
  await box.fill((await box.inputValue()).replace("错误提示放在字段下方", "错误提示紧贴字段下方"));
  await card.getByRole("button", { name: "批准" }).click();
  await expect(page.getByRole("status")).toContainText("已批准");
  await expect(page.locator(".card", { hasText: "补充错误提示位置" })).toHaveCount(0);
});

test("decide and persist", async () => {
  const card = page.locator(".card", { hasText: "失焦时校验还是提交时校验" });
  await expect(card.getByText("提出者建议", { exact: true })).toBeVisible();
  await expect(card.getByLabel(/影响后续编码/)).toBeChecked();
  await card.getByPlaceholder("理由").fill("用户更早看到错误");
  await card.getByRole("button", { name: "决定" }).click();
  await expect(page.getByRole("status")).toContainText(".ael/decisions/");
});

test("verify two tasks in one batch", async () => {
  await expect(page.locator(".wb-section-header", { has: page.locator("#h-ver") })).toContainText("2");
  await expect(page.getByText("空提交表单").first()).toBeVisible();
  const report = page.locator(".card", { hasText: "登录表单错误提示" }).locator("table");
  await expect(report.locator("tr", { hasText: "空提交显示错误" })).toContainText("通过");
  await expect(report.locator("tr", { hasText: "手机宽度" })).toContainText("跳过手机宽度没有设备");
  await expect(page.locator(".card", { hasText: "登录表单错误提示" })).toContainText("未验证 读屏软件");
  await page.locator("section", { has: page.locator("#h-ver") }).getByLabel("全选").check();
  await page.getByRole("button", { name: /通过所选 2/ }).click();
  await expect(page.getByRole("status")).toContainText("2 项已通过");
});

test("confirm or drop drafts", async () => {
  const card = page.locator(".card", { hasText: "做英文版" });
  await expect(card).toContainText("属于不做的事");
  page.once("dialog", (d) => d.accept("属于不做的范围"));
  await card.getByRole("button", { name: "不做" }).click();
  await expect(page.getByText("没有等你处理的事")).toBeVisible();
});

test("knowledge: pending change and editing", async () => {
  await page.getByRole("navigation", { name: "主导航" }).getByRole("link", { name: "规范与决策" }).click();
  await expect(page.getByText(/2 个已批准的改动等待下次/)).toBeVisible();
  await page.getByRole("link", { name: /表单/ }).first().click();
  await expect(page.locator(".markdown")).toContainText("提交时禁用按钮");
  await page.getByRole("button", { name: "编辑" }).click();
  const box = page.getByLabel("文件内容");
  await expect(box).toHaveValue(/错误提示紧贴字段下方/); // starts from the approved change not yet synced
  await box.fill((await box.inputValue()) + "\n必填项用星号标出。\n");
  await page.getByRole("button", { name: "查看改动" }).click();
  await expect(page.locator(".diff .add", { hasText: "必填项用星号标出" })).toBeVisible();
  await page.getByLabel(/改动说明/).fill("必填项标记");
  await page.getByRole("button", { name: /保存/ }).click();
  await expect(page.getByText(/2 个已批准的改动等待下次/)).toBeVisible(); // the new save replaced the earlier one
  await page.getByRole("tab", { name: "项目演进" }).click();
  await expect(page.getByText("首次同步，2 个文件")).toBeVisible();
});

test("tasks list and detail", async () => {
  await page.getByRole("navigation", { name: "主导航" }).getByRole("link", { name: "任务" }).click();
  await page.getByRole("tab", { name: "已完成" }).click();
  await expect(page.getByRole("link", { name: /登录表单错误提示/ })).toBeVisible();
  await page.getByRole("link", { name: /登录表单错误提示/ }).click();
  await expect(page.getByRole("heading", { name: /登录表单错误提示/ })).toBeVisible();
  await shot("3-task");
  await expect(page.getByText("abc123").first()).toBeVisible();
  await page.getByRole("tab", { name: /执行记录/ }).click();
  await expect(page.locator(".timeline")).toContainText("人工验证通过");
});

test("a person passes a task still waiting for agent verification", async () => {
  await page.getByRole("navigation", { name: "主导航" }).getByRole("link", { name: "任务" }).click();
  await page.getByRole("tab", { name: /^推进中/ }).click();
  await page.getByRole("link", { name: /密码表单错误提示/ }).click();
  await expect(page.locator(".wb-situation")).toContainText("可以直接点「验证通过」");
  page.once("dialog", (d) => d.accept("我在 /login 验过了"));
  await page.getByRole("button", { name: "验证通过" }).click();
  await expect(page.locator(".wb-detail-meta .tag").first()).toHaveText("完成");
  await page.getByRole("tab", { name: /执行记录/ }).click();
  await expect(page.locator(".timeline")).toContainText("我在 /login 验过了");
});

test("big tasks unfold into subtasks", async () => {
  await page.getByRole("navigation", { name: "主导航" }).getByRole("link", { name: "任务" }).click();
  await page.getByRole("tab", { name: /^未完成/ }).click();
  const row = page.locator(".wb-task-row", { hasText: "表单体验整体改造" });
  await expect(row).toContainText("1/3");
  await expect(page.getByRole("link", { name: /统一错误文案/ })).toHaveCount(0);
  await row.getByRole("button", { name: /展开/ }).click();
  await expect(page.getByRole("link", { name: /统一错误文案/ })).toBeVisible();
  await expect(page.getByRole("link", { name: /统一按钮禁用/ })).toBeVisible();
  // A subtask with its own subtasks unfolds too.
  await page.locator(".wb-task-row", { hasText: "统一表单布局" }).getByRole("button", { name: /展开/ }).click();
  await expect(page.getByRole("link", { name: /统一标签对齐/ })).toBeVisible();
  await shot("3-tasks-tree");

  // Narrower tabs list subtasks themselves, with their parent.
  await page.getByRole("tab", { name: /^已完成/ }).click();
  const done = page.locator(".wb-task-row", { hasText: "统一按钮禁用" });
  await expect(done).toContainText("属于 T-5");
  await page.getByRole("tab", { name: /^未完成/ }).click();
  await expect(page.getByRole("tab", { name: /^未完成/ })).toContainText("5");
  await row.getByRole("link", { name: /表单体验整体改造/ }).click();
  await expect(page.locator(".wb-situation")).toContainText("等 2 个子任务完成");
  await page.getByRole("button", { name: "新建子任务" }).first().click();
  await page.getByRole("dialog").getByLabel("标题").fill("统一必填标记");
  await page.getByRole("dialog").getByRole("button", { name: "保存" }).click();
  await expect(page.locator(".wb-subtask-list")).toContainText("统一必填标记");
  await expect(page.locator(".wb-section-header", { hasText: "子任务" })).toContainText("1/4");
  await page.getByRole("link", { name: /统一必填标记/ }).click();
  await expect(page.locator("a.wb-back-line")).toContainText("表单体验整体改造");
});

test("direction, report and correction", async () => {
  await page.getByRole("navigation", { name: "主导航" }).getByRole("link", { name: "方向" }).click();
  await expect(page.locator(".markdown")).toContainText("F1 表单体验");
  await page.getByRole("tab", { name: "周期报告" }).click();
  await page.getByLabel("开始日期").fill("2020-01-01");
  await page.getByRole("button", { name: "生成报告" }).click();
  await expect(page.getByText("近期重点 F2 在本期没有任何任务")).toBeVisible();
  await expect(page.getByText(/人工通过 3/)).toBeVisible();
  await shot("4-report");
  await page.getByRole("button", { name: "基于这份报告记录纠偏" }).click();
  await page.getByLabel("标题").fill("差点做了英文版");
  await page.getByLabel(/偏在哪里/).fill("分发建了多语言任务");
  await page.getByLabel(/为什么会偏/).fill("分发没读不做列表");
  await page.getByRole("button", { name: "记录", exact: true }).click();
  await expect(page.getByText(/纠偏已记录/)).toBeVisible();
});

test("settings: a token is shown once", async () => {
  await page.getByRole("link", { name: "项目设置" }).click();
  await page.getByLabel("Agent 名字").fill("agent-new");
  await page.getByRole("button", { name: "发 Agent token" }).click();
  await expect(page.getByText(/只显示这一次/)).toBeVisible();
  await expect(page.getByRole("cell", { name: "agent-new" })).toBeVisible();
});

test("switching projects reloads the page", async () => {
  await page.goto("/#/tasks/T-1");
  await expect(page.getByRole("heading", { name: /登录表单错误提示/ })).toBeVisible();
  await page.getByRole("button", { name: "项目", exact: true }).click();
  await page.getByRole("option", { name: /另一个项目/ }).click();
  await expect(page).toHaveURL(/#\/tasks$/);
  await page.goto("/#/inbox");
  await expect(page.getByRole("note")).toContainText("还没有方向"); // this project never synced a direction
  await shot("6-inbox-no-direction");
  const card = page.locator(".card", { hasText: "另一个项目的提案" });
  await card.getByRole("button", { name: "审阅" }).click();
  await card.getByRole("button", { name: "批准", exact: true }).click();
  await expect(page.getByRole("status")).toContainText("P-1 已批准");

  // A direction saved on the dashboard shows as saved before sync writes it,
  // and editing again starts from it.
  await page.getByRole("link", { name: "去填写方向" }).click();
  await page.getByRole("button", { name: "编写方向" }).click();
  let box = page.getByLabel("文件内容");
  await expect(box).toHaveJSProperty("readOnly", false);
  await box.fill("# 方向\n\n## 近期重点\n\n- F1 接口稳定\n");
  await page.getByLabel(/改动说明/).fill("初始化");
  await page.getByRole("button", { name: /保存/ }).click();
  await expect(page.getByRole("note")).toContainText("P-2「初始化」");
  await expect(page.locator(".markdown")).toContainText("F1 接口稳定");
  await page.getByRole("button", { name: "编辑" }).click();
  await expect(page.getByRole("dialog")).toContainText("P-2「初始化」");
  box = page.getByLabel("文件内容");
  await expect(box).toHaveValue(/F1 接口稳定/);
  await box.fill((await box.inputValue()) + "- F2 错误码统一\n");
  await page.getByLabel(/改动说明/).fill("补 F2");
  await page.getByRole("button", { name: /保存/ }).click();
  await expect(page.getByRole("note")).toContainText("P-3「补 F2」");
  await expect(page.locator(".markdown")).toContainText("F2 错误码统一");
  await shot("6-direction-saved");
  await page.goto("/#/inbox");
  await expect(page.getByRole("note")).toContainText("方向已在看板保存（P-3「补 F2」）");
  await page.getByRole("button", { name: "项目", exact: true }).click();
  await page.getByRole("option", { name: /演示项目/ }).click();
  await expect(page.locator(".card", { hasText: "另一个项目的提案" })).toHaveCount(0);
});

test("phone width has no horizontal scroll", async () => {
  await page.setViewportSize({ width: 390, height: 800 });
  for (const hash of ["#/inbox", "#/tasks", "#/knowledge", "#/direction"]) {
    await page.goto("/" + hash);
    await page.waitForLoadState("networkidle");
    await expect(page.locator("main .card, main .panel, main .wb-task-list, main .wb-empty").first()).toBeVisible();
    const overflow = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
    expect(overflow, hash).toBeLessThanOrEqual(0);
    await shot("5-phone-" + hash.slice(2));
  }
});
