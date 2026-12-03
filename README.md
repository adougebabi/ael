# AEL

**Agent loop 负责把活干下去，AEL 负责让项目不跑偏。**

AEL 管理 AI 开发的方向、规范、决策和验证。写代码、跑测试、提交由 Claude Code、Codex 等现有 Agent 完成；AEL 不托管、也不调度它们。

人只在四个地方介入，而且都可以隔一段时间集中处理一次：

| 介入点 | 人做什么 |
|---|---|
| 规范审阅 | 看 Agent 提出的规范改动（对照原文），批准、改了再批准或驳回；也可以直接编辑 |
| 决策 | Agent 遇到真实取舍时提出选项；人选择，并决定是否写进仓库供以后的 Agent 读 |
| 人工验证 | 需要人看的任务，按"验什么、怎么验、看哪里"批量通过或退回 |
| 方向审视 | 手动生成周期报告，对照方向检查进展；偏了就记录纠偏，把教训落成规则 |

## 东西放在哪

| 仓库里的 `.ael/`（知识，随代码走 Git） | Server（过程） |
|---|---|
| `direction.md`：方向锚点，由人写 | 任务及执行记录 |
| `specs/`：规范 | 收件箱：待审提案、待决策、待人工验证、草稿 |
| `decisions/`：影响编码的决策和纠偏记录 | 周期报告 |
| `project.json`：Server 地址和项目 ID | 知识镜像（只读）和尚未写入仓库的已批准改动 |

判断标准：一个新的 Agent 会话要写对代码，必须读到它吗？必须，就放仓库；否则放 Server。仓库里不放二进制、运行时或任务记录。

## 部署 Server

推荐用 Docker Compose（Server + Caddy HTTPS），见 [packaging/compose](packaging/compose/README.md)。

也可以直接运行二进制：

```sh
ael server project add demo --data /srv/ael
ael server user add lin --data /srv/ael < password.txt
ael server start --data /srv/ael --addr 0.0.0.0:7340   # 看板在同一地址
```

## 接入项目

在项目仓库里执行一次：

```sh
ael init --server https://ael.example.org --project demo   # 写 .ael/project.json 和 AGENTS.md/CLAUDE.md 里的 3 行入口
ael login < agent.token                                     # token 在看板「设置」里发；存在用户目录，不进仓库
# 编写 .ael/direction.md（init 会生成模板）
ael sync
git add .ael AGENTS.md CLAUDE.md && git commit -m "chore: connect AEL"
```

已经接入 AEL v2 的项目用 `ael migrate v2` 迁移：先导出、生成计划，人审后再执行。详见 [范围说明 §13](docs/scope-v3.md)。

## Agent 怎么用

入口文件只告诉 Agent 先运行 `ael context`。完整工作规则由 Server 下发，规则更新时不需要改项目。

```sh
ael context --paths web/src/forms          # 工作规则、方向，以及和这些路径相关的规范
ael context --spec backend/api              # 展开一条只列出标题的规范
ael task next --role dev --take             # 领取任务（角色：dispatch / dev / verify）
ael decide ask --task T-3 --question "…" --option a=方案A --option b=方案B --recommend a --persist
ael spec propose .ael/specs/web/forms.md --title "补充错误提示位置" --reason "…"
ael task done T-3 --summary "改了什么、怎么验证、还缺什么" --commit abc123
ael task next --role verify --take && ael task pass T-3   # 或 ael task back T-3 --reason "…"
```

一个 Agent 可以兼任所有角色，也可以开多个会话分别负责分发、开发和验证。Agent 之间只通过任务状态协作。同一任务退回 3 次后会自动转给人决定。没有可做的任务时，loop 停下来，不会为了继续而编造任务。

## 人怎么用

打开看板，主要看收件箱。不方便打开浏览器时，用个人 token 也可以在命令行处理：

```sh
ael inbox
ael spec review P-3 --approve
ael spec lint                      # 检查规范：paths、链接、summary、篇幅、迁移残留等
ael decide D-2 --choice a --reason "…" --persist
ael task verify T-5 T-6            # 批量通过；--back --note "…" 批量退回
ael report --since 2026-11-24
```

## 升级

- **Server**：镜像 `:latest` 跟随最新正式版，`docker compose pull server && docker compose up -d` 即可；也可以固定到具体版本。
- **客户端**：Server 推荐的版本比本地新时，命令会提示一次。运行 `ael upgrade` 会从签名的发行版下载，并用 cosign 验证发布者；旧版本保留为 `ael.previous`。离线环境用 `ael upgrade --from ael-client-*.tar.gz`。
- **项目仓库**：通常不需要改动。

## 文档

- [范围说明](docs/scope-v3.md)：定位、边界和规则
- [架构](docs/architecture.md)：模块、数据流和接口
- [Compose 部署](packaging/compose/README.md)
- [裁剪清单](docs/v3-cut-list.md)，以及 [v2 时期的文档存档](docs/archive/)

## 开发

需要 Go 1.26 和 Node 24。

```sh
go test ./...
npm --prefix web ci && npm --prefix web run build        # 看板构建到 internal/webui/dist，需要提交
(cd web && npx playwright test)                          # 用真实二进制跑浏览器测试
sh scripts/package.sh                                    # 四平台客户端包 + Server 包 + 清单，输出到 dist/release
```

版本号在 `internal/cli/cli.go`。打 `v<版本>` 标签后，CI 会构建、签名、发布 GitHub Release，并把 Server 镜像推送到 Docker Hub。
