# AEL 架构

本文说明 v3 的代码结构、数据流和接口。产品边界见 [范围说明](scope-v3.md)。

## 模块

```
cmd/ael              唯一的可执行文件：客户端命令 + Server
internal/kb          知识层：读取 .ael/direction.md、specs/、decisions/（只读、无依赖）
internal/task        任务内核：状态机、领取、退回、决策项、人工验证（SQLite）
internal/hub         Server：认证、知识镜像与提案、收件箱、报告、HTTP API
internal/cli         命令行：项目命令、工作命令、运维命令、升级
internal/migrate     AEL v2 → v3 迁移（只读 v2 文件和 API 格式）
internal/release     发行清单、签名校验、客户端包
internal/webui       嵌入的看板（web/ 构建产物）
web/                 Vue 3 看板源码与浏览器测试
packaging/           Server 镜像、Compose 部署、官方发行来源
```

依赖方向：`cli → hub → {kb, task}`，`cli → migrate → {kb, task}`，`cli → release`。`kb` 和 `task` 互不依赖，也不依赖其他包。

## 数据

**仓库（知识的唯一权威）**

| 文件 | 默认值 |
|---|---|
| `.ael/direction.md` | 二级标题是分组（如目标、近期重点、不做）；以 `F1`、`G2` 这类编号开头的条目可被任务引用；"不做"分组里的条目带排除标记 |
| `.ael/specs/**.md` | kind=spec，status=current，id=`spec/<相对路径>` |
| `.ael/decisions/*.md` | kind=decision 或 correction，status=accepted，文件名前缀的日期作为 date |

front matter 只写和默认值不同的字段，未知字段视为错误。坏文件只作为问题列出，不影响其他文件。

规范的 `paths` 决定它对哪些改动适用：目录前缀覆盖其下所有文件，每一段也可以写 glob（如 `internal/core/wake*`）；不写 `paths` 表示全局。`ael context` 按范围远近排序（精确命中 > glob > 目录前缀，越深越近），篇幅预算内给全文，比全文更近却放不下的列为"开工前必读"，其余只列标题和 `summary`（没写时取 Scope 段或第一段规则）。`ael spec lint` 检查 `paths` 是否匹配得到文件、是否过宽或和别的规范完全相同、相对链接、`summary`、篇幅、带日期的标题、重复小节和迁移残留；`ael spec propose` 提交前会自动检查。

**Server 数据目录**

| 文件 | 内容 |
|---|---|
| `hub.db` | 用户、会话、项目 token（只存哈希）、知识快照（按内容寻址）、提案、报告 |
| `tasks.db` | 任务、事件、决策项 |

`ael server backup` 用 `VACUUM INTO` 做一致性备份，服务运行时也能执行。

## 任务状态

```
draft → ready → developing → verifying → [human_verify] → done
           ↑           └→ waiting_decision ┘        │
           └────────────── 退回（计数）──────────────┘
```

- **领取**：记录执行者、角色和到期时间，过期后自动释放。
- **建任务**：Agent 建的任务必须引用存在、且不在"不做"分组里的方向条目，否则进入草稿。
- **大任务和子任务**：任务可以有上级任务（`parent`，可多层）。拆分时，持有大任务的人或 Agent 会自动释放它；大任务有未结束的子任务时不能被领取或验证；最后一个子任务结束后，如果至少有一个完成，大任务自动进入 verifying，做整体验收；全部取消则只记一条事件，等人处理。调整层级（`SetParent`）只能由人做，不改变状态。
- **人直接验证**：人可以在 `verifying` 或 `human_verify` 阶段直接通过（任务完成）或退回；在 `verifying` 阶段通过时视为人已覆盖 Agent 验证，并清掉验证者的领取。
- **防死循环**：累计退回 3 次后，自动生成一个"继续或取消"的决策项。
- **权限**：确认草稿、决策、人工验证、编辑或取消任务、导入任务，只能由人来做。调用者是人还是 Agent，由 Server 根据凭据判断。
- **事件**：每次状态变化记一条简短事件，这就是给人看的执行记录。

## 同步协议

`ael sync`（`ael context` 会先自动执行一次）分两轮：

1. 客户端把本地知识文件推给 Server。Server 存为快照，内容没变就不新建；然后返回已批准、但还没写进仓库的提案。
2. 客户端逐个处理这些提案：
   - 本地文件和提案的基准版本一致：写入；
   - 本地内容已经和提案相同：视为已应用；
   - 其他情况：回报"过期"，交给人处理。

   本地改动绝不会被覆盖。处理完后推送新状态，提交由 Agent 或人完成。

**多个 checkout**：同一项目常有多个分支、worktree 或容器里的 Agent 在 sync。提案由最先 sync 的 checkout 写入；其他 checkout 里如果某个文件还是被已写入提案替换掉的旧版本，Server 保留镜像里的新版，并把这个提案再发给它写入（不改变提案记录）。文件如果后来在提案之外被直接改过，仍以最后一次 sync 为准。

人在看板上再次编辑同一文件时，从还没写入的已保存版本开始；保存后替换掉之前那次（状态 `replaced`），sync 只写最新的一份。

提案的来源有 Agent 提交、人在看板上编辑、勾选了"写入仓库"的决策，以及纠偏记录。人提交的提案直接视为批准。Agent 不能修改方向。

"项目演进"由相邻快照之间的差异得出，并标注每处变化来自哪个提案。任务活动不计入演进。

## 接口

- `/api/login`、`/api/logout`、`/api/me`、`/api/version`（公开）、`/api/guidance`、`/api/projects`
- `/api/projects/{p}/` 下的接口：
  - 任务：`tasks`、`tasks/{id}`、`tasks/{id}/{take|release|done|pass|back|confirm|cancel|parent}`、`tasks/import`、`next`、`reviews`
  - 决策：`decisions`、`decisions/{id}/decide`
  - 收件箱：`inbox`
  - 知识：`sync`、`knowledge`、`knowledge/file`、`evolution`、`proposals`、`proposals/{id}`、`proposals/{id}/review`、`corrections`
  - 报告：`reports`、`reports/{id}`
  - Token：`tokens`、`tokens/{id}`
- 认证方式：
  - 浏览器：会话 Cookie（HttpOnly，SameSite=Strict），写操作要带 `X-AEL-CSRF` 头；
  - CLI：`Authorization: Bearer`。Agent token 只能访问所属项目；个人 token 以签发它的人的身份操作。
- 每个响应都带 `X-AEL-Server-Version` 和 `X-AEL-Recommended-Client` 两个头，客户端据此提示升级。

## 信任模型

AEL 不在机器层面证明 Agent 诚实：不扫描工作区，不做文件指纹或证据哈希链。可信度来自三方面：

1. 开发和验证由不同角色承担；
2. 人工批量抽验；
3. Git 历史和 diff。

任务记录里的 commit 只作为引用，不作为校验依据。

## 发行

`scripts/package.sh` 会构建：

- 看板；
- 四个平台（darwin/linux × arm64/amd64）的 `ael` 二进制；
- 每个平台一个客户端包、每个 Linux 架构一个 Server 包；
- 记录所有产物哈希的 `manifest.json`。

CI 在打 `v*` 标签时用 cosign 签名清单、发布 GitHub Release，并构建 scratch 基础镜像推送到 Docker Hub：正式版推送 `:<版本>` 并移动 `:latest`，main 分支只推送 `:main`，预发布版不动 `:latest`。

`ael upgrade` 只从内置的官方来源（或 `--source` 指定的可信来源）下载，验证签名和哈希、执行新二进制核对版本后，原子替换当前可执行文件。
