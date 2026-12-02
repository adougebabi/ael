---
summary: 知识进仓库，过程进 Server；仓库文件是知识的唯一权威
paths: [internal/kb, .ael]
---

# 知识与过程的存储划分

判断标准：一个新的 Agent 会话要写对代码，必须读到它吗？

- 必须读到：属于知识，放仓库。包括 `.ael/direction.md`、`.ael/specs/**`、`.ael/decisions/*`。
- 不必读到：属于过程，放 Server。包括任务、执行摘要、验证结果、收件箱、报告。

规则：

1. 仓库内知识文件是唯一权威。Server 只保存镜像（按 commit 标注版本）和待写入的提案，不能在 Server 上维护另一份可编辑的副本。
2. 提案（proposed）不写入仓库。人批准后由 `ael sync` 写成文件，再由 Agent 或人提交。
3. 一个文件读不出来时，作为 Issue 报告，不能让其他文件跟着失效，也不能当成"没有规范"。
4. 文件位置决定默认值：`specs/` 下是 spec，`decisions/` 下是 decision 或 correction。front matter 只需要写和默认值不同的字段，未知字段视为错误。
5. 只有影响后续编码的决策才进仓库；任务内的一次性取舍只留在 Server 的任务记录里。
