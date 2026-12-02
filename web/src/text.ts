import MarkdownIt from "markdown-it";
import type { Status } from "./types";

// Knowledge files are data written by people and agents: no raw HTML, no
// images, no data: or protocol-relative links.
const md = new MarkdownIt({ html: false, linkify: true, typographer: false });
md.disable("image");
const valid = md.validateLink.bind(md);
md.validateLink = (url) => valid(url) && !/^data:|^\/\//i.test(url);
md.renderer.rules.link_open = (tokens, i, options, _env, self) => {
  tokens[i].attrSet("rel", "noopener noreferrer");
  tokens[i].attrSet("target", "_blank");
  return self.renderToken(tokens, i, options);
};
export function markdown(src: string): string { return md.render(src || ""); }

/** Strip YAML front matter for reading. */
export function body(raw: string): string {
  const m = /^---\n[\s\S]*?\n---\n?/.exec(raw);
  return m ? raw.slice(m[0].length) : raw;
}

export const statusText: Record<Status, string> = {
  draft: "草稿", ready: "待开发", developing: "开发中", verifying: "待验证", human_verify: "待人工验证",
  waiting_decision: "等待决策", done: "完成", cancelled: "已取消",
};

export const kindText: Record<string, string> = { spec: "规范", decision: "决策", correction: "纠偏", direction: "方向" };

export function when(iso?: string): string {
  if (!iso) return "";
  const d = new Date(iso);
  if (isNaN(d.getTime())) return "";
  const now = new Date();
  const same = d.toDateString() === now.toDateString();
  const pad = (n: number) => String(n).padStart(2, "0");
  const hm = pad(d.getHours()) + ":" + pad(d.getMinutes());
  if (same) return "今天 " + hm;
  return (d.getFullYear() === now.getFullYear() ? "" : d.getFullYear() + "-") + pad(d.getMonth() + 1) + "-" + pad(d.getDate()) + " " + hm;
}

export interface DiffLine { kind: "same" | "add" | "del"; text: string; a?: number; b?: number }

/** Line diff by longest common subsequence; fine for knowledge files. */
export function diffLines(a: string, b: string): DiffLine[] {
  const x = a ? a.replace(/\n$/, "").split("\n") : [];
  const y = b ? b.replace(/\n$/, "").split("\n") : [];
  const n = x.length, m = y.length;
  if (n * m > 4_000_000) {
    return [...x.map((t, i) => ({ kind: "del" as const, text: t, a: i + 1 })), ...y.map((t, j) => ({ kind: "add" as const, text: t, b: j + 1 }))];
  }
  const L = Array.from({ length: n + 1 }, () => new Uint32Array(m + 1));
  for (let i = n - 1; i >= 0; i--) for (let j = m - 1; j >= 0; j--) L[i][j] = x[i] === y[j] ? L[i + 1][j + 1] + 1 : Math.max(L[i + 1][j], L[i][j + 1]);
  const out: DiffLine[] = [];
  let i = 0, j = 0;
  while (i < n && j < m) {
    if (x[i] === y[j]) { out.push({ kind: "same", text: x[i], a: i + 1, b: j + 1 }); i++; j++; }
    else if (L[i + 1][j] >= L[i][j + 1]) { out.push({ kind: "del", text: x[i], a: i + 1 }); i++; }
    else { out.push({ kind: "add", text: y[j], b: j + 1 }); j++; }
  }
  while (i < n) { out.push({ kind: "del", text: x[i], a: i + 1 }); i++; }
  while (j < m) { out.push({ kind: "add", text: y[j], b: j + 1 }); j++; }
  return out;
}
