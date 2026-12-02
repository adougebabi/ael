# AEL v3 裁剪清单

> 依据：[scope-v3.md](scope-v3.md)。分支：`v3-rescope`。
> 结论分三类：**保留**（基本原样复用）、**改造**（取其中可用部分，去掉与 v3 无关的耦合）、**删除**。
> 行数为非测试代码；测试随所属代码一起处理。

## 总体判断

- 现有 `internal/core` 的任务模型深度绑定了领取令牌、候选指纹、证据、门禁和 Epic，`service.go` 一个文件就有约 2,000 行。**任务内核不裁剪，直接重写**；新模型只有状态机、角色领取、退回计数和决策等待，预计 1,000 行以内。
- 可以复用的价值主要在三处：规范的解析与浏览、Server 的 HTTP 骨架、认证和备份，以及前端外壳加 Markdown 阅读，再加上发行流水线。

## Go：`internal/`

| 包 | 行数 | 结论 | 说明 |
|---|---:|---|---|
| `core` | 14,279 | **重写** | 新建 `internal/task`，只包含状态机、领取（执行者 + 到期时间）、退回计数、决策项和验证项。可以参考的只有 `model.go` 的 Definition 字段和 `review_brief.go`（验证说明结构）。其余文件全部删除，包括 candidate、lease、epic、decomposition、findings、remote_*、authority_*、workbench、verify 等。 |
| `knowledge` | 1,614 | **改造** | 保留 `knowledge.go` 的 Record、ReadAll、Validate、Search、inScope，`browse.go` 的浏览和摘要，以及 `catalog.go` 的 parseSource。先解除对 `core.Service` 的依赖，再把目录改为 `.ael/specs` 和 `.ael/decisions`。删除 `authority.go`、`finding_changes.go`、`versions.go`（版本改由 Git 和 Server 镜像提供），以及 `changes.go` 中由任务生成的演进逻辑。演进只从知识文件的变更生成。 |
| `server` | 12,433 | **改造** | 保留 `server.go` 的路由骨架、`standalone_http.go` 和 `standalone_store.go`（用户、项目、token、登录，去掉成员角色矩阵）、`server_backup.go`、`server_restore.go`、`standalone_health.go`、`client_release.go`（推荐客户端版本）。删除 artifact_*、authority_import、portable_*、remote_runner*、remote_findings、finding_*、remote_epic_integration、remote_queue、remote_recovery、clone_access、maintenance（drain/quiesce）、onboarding、migration。新增：任务 API、三个收件箱、知识镜像和变更提案、周期报告、Agent 指引下发。 |
| `store` | 346 | **改造** | 保留 SQLite 打开方式（WAL、busy_timeout），重写表结构。删除 workspace_locks、outbox、submissions。 |
| `release` | 787 | **保留** | manifest、source、package 继续用于 Server 镜像和客户端 CLI 的签名发行。 |
| `bootstrap` | 4,401 | **改造（大幅缩减）** | 只保留 `upgrade.go`、`upgrade_check.go`、`update_source.go` 中机器级客户端升级的部分。删除 portable、clone_runtime、remote_entry、authority_transfer、project_upgrade、update_project、update_guard、update_maintenance、rollback 等，因为项目内不再携带运行时。`bootstrap.go` 的 init 重写为只写 `.ael/project.json` 和入口说明。 |
| `remote` | 1,485 | **改造** | 保留 `client.go`、`profile.go`（服务地址和 token 配置）、`protocol.go`、`tls.go`，作为新的薄客户端。删除 candidate、clone_identity、cache、request_digest。 |
| `migration` | 1,740 | **删除并新建** | 删除 Trellis 迁移器。新建 `internal/migrate`，只负责 v2→v3 迁移（见 scope §13）。它只读 v2 文件格式，不依赖旧代码。 |
| `execution` | 557 | **删除** | 不再托管 Agent 进程。 |
| `process` | 104 | **删除** | 进程身份只服务于租约。 |
| `projectmode` | 48 | **删除** | |
| `securityfs` | 67 | **评估后保留** | 如果客户端存 token 文件时需要权限保护，就保留，否则删除。 |

## Go：`cmd/ael`（12,176 行）

| 结论 | 文件 |
|---|---|
| **改造** | `main.go`（命令分发，按 scope §8 只保留约十条命令）、`output.go`（文本和 JSON 输出）、`version.go`、`upgrade.go`、`update_notice.go`、`standalone.go`、`server_health.go`、`server_storage.go`（备份和恢复入口） |
| **删除** | 所有 `remote_runner_*`、`remote_agent_*`、`remote_take`、`remote_keepalive`、`remote_candidate`、`remote_artifact`、`remote_finding`、`remote_entry`、`remote_context`、`remote.go`、`clone_*`、`authority_transfer`、`recovery*`、`tool_*`、`onboarding*`、`portable_upgrade`、`client_policy`、`release.go`、`server_session`、`server_maintenance` |
| **新建** | `context.go`、`sync.go`、`task.go`、`decide.go`、`spec.go`、`report.go`、`init.go` |

`remote_decision.go`（76 行）可以作为 `decide.go` 的参考。

## 前端：`web/`

| 结论 | 文件 |
|---|---|
| **保留** | `MarkdownBody.vue`、`MaterialBody.vue`、`reading.ts`、`api.ts`、`router.ts`、`AppIcon` 和 `MenuPopover` 等基础组件 |
| **改造** | `App.vue` 和 `StandaloneApp.vue`（合并为一个外壳：登录、项目切换、导航改为"收件箱 / 任务 / 规范与决策 / 方向"）、`KnowledgePage.vue`（加编辑和 diff 审阅）、`TaskList.vue`（全景任务列表）、`EvolutionPage.vue`（改为知识变更时间线）、`display.ts`（只留通用格式化）、`ReviewPanel.vue`（并入批量验证） |
| **新建** | 收件箱页（规范提案、决策、验证三栏，支持批量）、方向页（方向锚点、周期报告、纠偏记录）、简化版任务详情页 |
| **删除** | `TaskPage.vue`（1,360 行，由简化详情替代）、`SettingsPage.vue`、`ProjectStoragePanel`、`ManualReviewDialog`、`FindingActions`、`FindingPanel`、`EpicOverview`、`EvidenceComparison`、`QueueOwnership`、`TaskFlowOwner`、`ImportedHistory`、`TaskDiagnostics`、`DeliverySummary`、`RemoteServicePanel`、`CreateTask.vue`、`MaterialsPage.vue`、`remoteDashboard.ts`、`src/mock/` |
| **测试** | `web/tests/` 下的 18 个 spec 全部删除。新页面重新写少量端到端测试。mock 场景模式等页面稳定后再决定是否恢复。 |

## 其他

| 路径 | 结论 | 说明 |
|---|---|---|
| `assets/skills/ael-work/**` | **重写** | 仓库内入口缩到几行。正文由 Server 通过 `ael context` 下发，目标是一屏以内。 |
| `assets/skills/ael-migrate-legacy` | **删除** | |
| `assets/*.json`、`schemas/` | **重写** | 只保留任务定义、决策项、规范提案的 schema |
| `assets/project-launcher.sh` | **删除** | 项目内不再携带启动器 |
| `scripts/*_acceptance.py`、`*_demo.py`、`workbench_demo_fixture.py`、`web_mock_capture.py`、`ui_usability_*`、`scripts/history/` | **删除** | 共约 40 个 |
| `scripts/package.sh`、`release-build.sh`、`release_package.py`、`release_publish.py`、`server_image.py`、`server_registry.py`、`install.sh`、`uninstall.sh` | **改造** | 产物收敛为 Server 镜像和客户端 CLI 两类，不再生成项目内四平台运行时 |
| `.github/workflows/release.yml` | **改造** | 跟随上面的产物调整 |
| `docs/*` | **删除或归档** | 只保留 `scope-v3.md` 和本清单；`architecture.md` 按 v3 重写。旧报告如需留存，移到 `docs/archive/` |
| `AEL-V1-local-implementation-prompt.md` | **归档** | 移到 `docs/archive/` |
| `README.md` | **重写** | 一页以内：定位、安装 Server、接入项目、Agent 怎么用 |
| `testdata/` | **按需保留** | 规范解析相关的夹具保留，其余删除 |
| `internal/server/ui/` | **重新生成** | 前端构建产物 |

## 实施顺序

一次性大删除会让分支长时间编译不过。建议**先建新、后删旧**：

1. **知识层**：把 `knowledge` 中可复用的部分解耦成独立包，接上 `.ael/specs` 和 `.ael/decisions`，补单元测试。
2. **任务内核**：新建 `internal/task`，包括状态机、角色领取、退回计数，以及决策项和验证项的数据结构，补单元测试。
3. **Server**：在保留的骨架上接入新的任务、收件箱、知识镜像、提案和报告 API，以及 Agent 指引下发。
4. **客户端 CLI**：新的 `cmd/ael` 命令集，加上 `sync`。
5. **v2 迁移**：`ael migrate v2 --dry-run`、执行，以及 Remote v2 Server 任务导入；用现有 `testdata` 和一个真实 v2 项目副本验证。
6. **一次性删除**：删除旧的 `core`、`migration`、`execution` 和 remote/runner 相关代码、脚本、测试和文档，确认能编译、测试通过。
7. **前端**：外壳、收件箱、任务全景、规范编辑和审阅、方向页。
8. **发行**：收敛打包流水线，重写 README 和 Skill。

每一步都单独提交，可以分别审阅。
