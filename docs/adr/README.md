# 架构决策记录

本目录保存 Cloudlet 的架构决策记录。每条记录回答三个问题：选了什么、为什么、放弃了什么。更改已有决策时新增一条记录，并在旧记录中更新状态。

| 编号 | 决策 | 状态 |
| --- | --- | --- |
| [ADR-0001](0001-modular-monolith.md) | 采用 Go 模块化单体 | 已采纳 |
| [ADR-0002](0002-separate-http-ports.md) | 管理 API 与 Gateway 监听独立端口 | 已采纳 |
| [ADR-0003](0003-postgresql-and-artifact-storage.md) | PostgreSQL 保存元数据，本地产物目录保存部署文件 | 已采纳 |
| [ADR-0004](0004-independent-runtime-containers.md) | 运行时在独立容器中执行 | 已采纳 |
| [ADR-0005](0005-optimistic-task-version.md) | 任务分派检查 `expected_version` | 已采纳 |

## 模板

```markdown
# ADR-0006 决策标题

- 状态：提议
- 日期：YYYY-MM-DD

| 问题 | 内容 |
| --- | --- |
| 选了什么 |  |
| 为什么 |  |
| 放弃了什么 |  |

## 影响

## 依据
```
