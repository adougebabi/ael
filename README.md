# AEL

**Agent loop 负责把活干下去，AEL 负责让项目不跑偏。**

AEL 管理 AI 开发的方向、规范、决策和验证。写代码、跑测试由 Claude Code、Codex 等现有 Agent 完成。人只在四处介入：

1. 审阅和编辑规范
2. 做决策
3. 批量做人工验证
4. 定期对照方向检查进展；发现偏了就记录纠偏，并把教训落成规则

## 东西放在哪

| 放在仓库 `.ael/`（随代码走 Git） | 放在 Server |
|---|---|
| `direction.md` 方向锚点（人写）<br>`specs/` 规范<br>`decisions/` 影响编码的决策和纠偏记录 | 任务和执行记录、收件箱、周期报告、知识镜像、待审提案 |

## 快速开始

```sh
# Server（运维）
ael server project add demo --data /srv/ael
ael server user add lin --data /srv/ael < password.txt
ael server token --data /srv/ael --project demo --user lin --label agent-dev > agent.token
ael server start --data /srv/ael --addr 0.0.0.0:7340

# 项目（一次）
ael init --server https://ael.example.org --project demo
ael login < agent.token
ael sync        # 然后提交 .ael/ 和 AGENTS.md / CLAUDE.md

# Agent 日常
ael context --paths web/src/forms
ael task next --role dev --take
ael task done T-3 --summary "..." --commit abc123
```

完整命令见 `ael help`。从 AEL v2 迁移见 `ael migrate v2`。

## 文档

- [范围说明](docs/scope-v3.md)：v3 的定位、边界和规则
- [裁剪清单](docs/v3-cut-list.md)：从 v2 保留、改造和删除了什么
- v2 时期的文档保存在 [docs/archive](docs/archive/)

## 开发

需要 Go 1.26。

```sh
go test ./...
go build -o ael ./cmd/ael
```
