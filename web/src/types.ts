// Shapes returned by the AEL v3 server (internal/hub, internal/task, internal/kb).

export type Status = "draft" | "ready" | "developing" | "verifying" | "human_verify" | "waiting_decision" | "done" | "cancelled";
export interface Actor { name: string; kind: "human" | "agent" }
export interface Brief { what: string; how?: string; where?: string }
export interface Definition {
  title: string; goal?: string; acceptance?: string[]; direction?: string[]; paths?: string[];
  priority?: number; verify?: string; human_verify?: boolean; origin?: string; ref?: string; parent?: string;
  depends_on?: string[]; verify_on?: string;
}
export interface Check { name: string; result: "pass" | "fail" | "skip"; detail?: string }
export interface Verification { pass: boolean; checks?: Check[]; uncovered?: string[]; evidence?: string[]; by: Actor; at: string }
export interface Progress { total: number; open: number; done: number; cancelled: number }
export interface Task {
  id: string; definition: Definition; status: Status; draft_reason?: string;
  claim?: { actor: Actor; role: string; until: string }; resume_to?: string; bounces: number;
  summary?: string; commits?: string[]; branch?: string; brief?: Brief; verification?: Verification; created_by: Actor; created_at: string; updated_at: string; done_at?: string;
  children?: Progress;
}
export interface TaskEvent { seq: number; at: string; actor: Actor; kind: string; from?: Status; to?: Status; note?: string; commits?: string[] }
export interface Option { key: string; title: string; detail?: string }
export interface Decision {
  id: string; task?: string; question: string; context?: string; options?: Option[]; recommendation?: string;
  suggest_persist: boolean; auto?: boolean; status: "open" | "decided"; choice?: string; reason?: string; persist: boolean;
  asked_by: Actor; asked_at: string; decided_by?: Actor; decided_at?: string;
}
export interface Proposal {
  id: string; path: string; delete?: boolean; content?: string; base_hash: string; title: string; reason?: string;
  source: string; task?: string; decision?: string; author: Actor; status: string; review?: boolean; note?: string;
  reviewer?: Actor; commit?: string; created: string; updated: string;
}
export interface Doc {
  id: string; title: string; kind: "spec" | "decision" | "correction" | "direction"; status: string; summary?: string;
  paths: string[] | null; date?: string; superseded_by?: string; direction?: string[]; tasks?: string[];
  path: string; hash: string; body: string;
}
export interface DirectionItem { id: string; title: string; section: string; excluded: boolean }
export interface Direction extends Doc { items: DirectionItem[] }
export interface Issue { path: string; code: string; message: string }
export interface Mirror {
  snapshot: { seq: number; commit: string; pushed_by: string; at: string } | null;
  direction?: Direction; docs: Doc[]; issues: Issue[];
}
export interface Change { path: string; change: string; id?: string; title?: string; kind?: string; proposal?: string }
export interface Evolution { seq: number; at: string; commit: string; pushed_by: string; baseline?: boolean; files?: number; changes: Change[] }
export interface Inbox { proposals: Proposal[]; decisions: Decision[]; verify: Task[]; drafts: Task[]; stale: Proposal[]; direction_notice?: string }
export interface TaskRef { id: string; title: string; status: Status; summary?: string; bounces?: number; direction?: string[] }
export interface Report {
  id: string; created: string; by: string; since: string; until: string;
  direction: { item: DirectionItem; done: TaskRef[]; open: TaskRef[] }[];
  unanchored: TaskRef[]; drafts: TaskRef[]; knowledge: Evolution[]; decided: Decision[]; open_decisions: number;
  loop: { created: number; done: number; bounces: number; escalations: number; human_passed: number; human_back: number };
  signals: string[];
}
export interface Project { id: string; name: string; created: string }
export interface TokenInfo { id: number; project: string; kind: string; label: string; created_by: string; created: string; revoked: boolean }
