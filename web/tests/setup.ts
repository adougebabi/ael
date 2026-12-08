import { execFileSync, spawn } from "node:child_process";
import { mkdtempSync, writeFileSync } from "node:fs";
import { homedir, tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const base = "http://127.0.0.1:17350";
const root = resolve(fileURLToPath(new URL(".", import.meta.url)), "../..");

export default async function setup() {
  // /tmp may be mounted noexec, so the binary lives under the user cache.
  const bin = process.env.AEL_BIN || join(homedir(), ".cache", "ael-e2e", "ael");
  if (!process.env.AEL_BIN) {
    const go = process.env.GO || join(homedir(), ".local/share/mise/installs/go/1.26.11/bin/go");
    execFileSync(go, ["build", "-o", bin, "./cmd/ael"], { cwd: root, stdio: "inherit", env: { ...process.env, GOTMPDIR: process.env.GOTMPDIR || join(homedir(), ".cache/ael-fs/gotmp") } });
  }
  const data = mkdtempSync(join(tmpdir(), "ael-e2e-"));
  const run = (args: string[], input = "") => execFileSync(bin, [...args, "--data", data], { input }).toString().trim();
  run(["server", "project", "add", "demo", "--name", "演示项目"]);
  run(["server", "user", "add", "lin"], "correct horse battery\n");
  const dev = run(["server", "token", "--project", "demo", "--user", "lin", "--label", "agent-dev"]);
  const verifier = run(["server", "token", "--project", "demo", "--user", "lin", "--label", "agent-verify"]);
  // A second project, to check that switching projects reloads every page.
  run(["server", "project", "add", "other", "--name", "另一个项目"]);
  const otherDev = run(["server", "token", "--project", "other", "--user", "lin", "--label", "agent-dev"]);

  const server = spawn(bin, ["server", "start", "--data", data, "--addr", "127.0.0.1:17350"], { stdio: "ignore", detached: true });
  server.unref();
  writeFileSync(join(tmpdir(), "ael-e2e.pid"), String(server.pid));
  for (let i = 0; i < 100; i++) {
    try { if ((await fetch(base + "/healthz")).ok) break; } catch {}
    await new Promise((r) => setTimeout(r, 100));
  }

  const call = async (token: string, method: string, path: string, body?: unknown) => {
    const res = await fetch(base + "/api/projects/demo/" + path, { method, headers: { Authorization: "Bearer " + token, "Content-Type": "application/json" }, body: body ? JSON.stringify(body) : undefined });
    const json = await res.json();
    if (!res.ok) throw new Error(path + ": " + JSON.stringify(json));
    return json;
  };
  const spec = "---\npaths: [web]\nsummary: 表单交互规则\n---\n\n# 表单\n\n提交时禁用按钮。\n";
  await call(dev, "POST", "sync", { files: [
    { path: ".ael/direction.md", content: "# 方向\n\n## 近期重点\n\n- F1 表单体验\n- F2 移动端适配\n\n## 不做\n\n- N1 多语言\n" },
    { path: ".ael/specs/web/forms.md", content: spec },
  ] });
  // One spec proposal from an agent.
  await call(dev, "POST", "proposals", { path: ".ael/specs/web/forms.md", content: spec + "\n错误提示放在字段下方。\n", title: "补充错误提示位置", reason: "做 F1 时发现规范没写" });
  // Two tasks that end in the human verification inbox.
  for (const title of ["登录表单错误提示", "注册表单错误提示"]) {
    const t = await call(dev, "POST", "tasks", { title, direction: ["F1"], human_verify: true, acceptance: ["错误提示在字段下方"] });
    await call(dev, "POST", `tasks/${t.id}/take`, { role: "dev" });
    await call(dev, "POST", `tasks/${t.id}/done`, { summary: "加了错误提示；单测通过", commits: ["abc123"] });
    await call(verifier, "POST", `tasks/${t.id}/take`, { role: "verify" });
    await call(verifier, "POST", `tasks/${t.id}/pass`, {
      brief: { what: "错误提示的位置", how: "空提交表单", where: "/login" },
      checks: [{ name: "空提交显示错误", result: "pass" }, { name: "手机宽度", result: "skip", detail: "没有设备" }],
      uncovered: ["读屏软件"], evidence: ["reports/forms.json"],
    });
  }
  // A task waiting on a decision, and a draft that does not fit the direction.
  const t = await call(dev, "POST", "tasks", { title: "表单校验时机", direction: ["F1"] });
  await call(dev, "POST", `tasks/${t.id}/take`, { role: "dev" });
  await call(dev, "POST", "decisions", { task: t.id, question: "表单在失焦时校验还是提交时校验？", options: [{ key: "blur", title: "失焦时" }, { key: "submit", title: "提交时" }], recommendation: "blur", suggest_persist: true });
  await call(dev, "POST", "tasks", { title: "做英文版", direction: ["N1"] });
  // A big task split into subtasks: one finished, one still open.
  const epic = await call(dev, "POST", "tasks", { title: "表单体验整体改造", direction: ["F1"], acceptance: ["所有表单行为一致"] });
  const part1 = await call(dev, "POST", "tasks", { title: "统一按钮禁用", parent: epic.id, verify: "none" });
  await call(dev, "POST", "tasks", { title: "统一错误文案", parent: epic.id });
  const deeper = await call(dev, "POST", "tasks", { title: "统一表单布局", parent: epic.id });
  await call(dev, "POST", "tasks", { title: "统一标签对齐", parent: deeper.id });
  await call(dev, "POST", `tasks/${part1.id}/take`, { role: "dev" });
  await call(dev, "POST", `tasks/${part1.id}/done`, { summary: "提交中禁用按钮", commits: ["def456"] });
  // A human-verified task still waiting for agent verification; no verifier picks it up.
  const waiting = await call(dev, "POST", "tasks", { title: "密码表单错误提示", direction: ["F1"], human_verify: true });
  await call(dev, "POST", `tasks/${waiting.id}/take`, { role: "dev" });
  await call(dev, "POST", `tasks/${waiting.id}/done`, { summary: "加了错误提示", commits: ["fed789"] });
  const other = await fetch(base + "/api/projects/other/proposals", { method: "POST", headers: { Authorization: "Bearer " + otherDev, "Content-Type": "application/json" }, body: JSON.stringify({ path: ".ael/specs/api.md", content: "# 接口\n\n错误码用大写。\n", title: "另一个项目的提案", reason: "切换项目测试" }) });
  if (!other.ok) throw new Error("other proposal: " + await other.text());
}
