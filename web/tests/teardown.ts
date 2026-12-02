import { readFileSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";

export default async function teardown() {
  const file = join(tmpdir(), "ael-e2e.pid");
  try { process.kill(Number(readFileSync(file, "utf8"))); } catch {}
  rmSync(file, { force: true });
}
