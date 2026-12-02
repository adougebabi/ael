import { ref } from "vue";

export class ApiError extends Error {
  constructor(public status: number, public code: string, message: string) { super(message); }
}

let csrf = "";
export function setCSRF(value: string) { csrf = value; }

/** The project the dashboard is looking at. */
export const project = ref("");

async function call<T>(method: string, url: string, body?: unknown): Promise<T> {
  const headers: Record<string, string> = { Accept: "application/json" };
  if (body !== undefined) headers["Content-Type"] = "application/json";
  if (method !== "GET" && csrf) headers["X-AEL-CSRF"] = csrf;
  const res = await fetch(url, { method, headers, body: body === undefined ? undefined : JSON.stringify(body), credentials: "same-origin", cache: "no-store" });
  const text = await res.text();
  const data = text ? JSON.parse(text) : null;
  if (!res.ok) {
    const e = data?.error || {};
    throw new ApiError(res.status, e.code || "HTTP_" + res.status, e.message || res.statusText);
  }
  return data as T;
}

export const api = {
  get: <T>(url: string) => call<T>("GET", url),
  post: <T>(url: string, body: unknown = {}) => call<T>("POST", url, body),
  put: <T>(url: string, body: unknown) => call<T>("PUT", url, body),
  del: <T>(url: string) => call<T>("DELETE", url),
};

/** URL under the current project. */
export function p(path: string, query?: Record<string, string | number | undefined>): string {
  let url = "/api/projects/" + encodeURIComponent(project.value) + "/" + path;
  if (query) {
    const q = new URLSearchParams();
    for (const [k, v] of Object.entries(query)) if (v !== undefined && v !== "") q.set(k, String(v));
    const s = q.toString();
    if (s) url += "?" + s;
  }
  return url;
}

const messages: Record<string, string> = {
  UNAUTHORIZED: "登录已失效，请重新登录",
  FORBIDDEN: "没有权限执行这个操作",
  CSRF: "页面已过期，请刷新",
  WRONG_STATE: "状态已经变化，请刷新后再试",
  NOT_FOUND: "找不到对象",
  CLAIMED: "已被其他执行者领取",
  INVALID_KNOWLEDGE: "文件格式不正确",
};

export function explain(e: unknown): string {
  if (e instanceof ApiError) return (messages[e.code] ? messages[e.code] + "：" : "") + e.message;
  return String(e);
}
