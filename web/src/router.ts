import { ref } from "vue";

// Hash routes: #/inbox, #/tasks, #/tasks/T-3, #/knowledge, #/knowledge?path=..., #/direction, #/settings
function parse() {
  const u = new URL((location.hash.slice(1) || "/inbox"), location.origin);
  const parts = u.pathname.split("/").filter(Boolean).map(decodeURIComponent);
  return { page: parts[0] || "inbox", id: parts[1] || "", query: u.searchParams };
}

export const route = ref(parse());
window.addEventListener("hashchange", () => { route.value = parse(); window.scrollTo(0, 0); });

export function go(path: string, query?: Record<string, string>) {
  let h = "#" + path;
  if (query) {
    const q = new URLSearchParams(Object.entries(query).filter(([, v]) => v)).toString();
    if (q) h += "?" + q;
  }
  if (location.hash !== h) location.hash = h;
}

export function href(path: string, query?: Record<string, string>) {
  const q = query ? new URLSearchParams(Object.entries(query).filter(([, v]) => v)).toString() : "";
  return "#" + path + (q ? "?" + q : "");
}
