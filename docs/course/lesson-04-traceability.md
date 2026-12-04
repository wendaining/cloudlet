# 第 4 课需求追溯矩阵 v1

本矩阵在[第 3 课追溯矩阵 v0](lesson-03-traceability.md)的基础上增加模型元素列。追溯链为调研证据（F1 至 F6）到用户故事（Issue #31 至 #54），再到需求、用例与分析模型元素。模型源文件位于 [models/README.md](../../models/README.md)，类图文件为 [class-model](../../models/class-model.mmd)，下表只列与当前需求直接相关的类名。

| 需求 ID | 用例 | 用户故事 | 模型元素 | 调研依据 |
| --- | --- | --- | --- | --- |
| FR-01 | UC-01 | [#31](https://github.com/wendaining/cloudlet/issues/31) | `User`、`Session`，[seq-uc01-login](../../models/seq-uc01-login.mmd) | F4 |
| FR-02 | UC-02 | [#32](https://github.com/wendaining/cloudlet/issues/32) | `Project`、`ProjectMember`，[seq-uc02-members](../../models/seq-uc02-members.mmd) | F4 |
| FR-03 | UC-03 | [#33](https://github.com/wendaining/cloudlet/issues/33) | `Project`、`ProjectMember`、`Operation`，[seq-uc03-resource-status](../../models/seq-uc03-resource-status.mmd) | F4、F5 |
| FR-04 | UC-04 | [#34](https://github.com/wendaining/cloudlet/issues/34) | `Worker`、`Deployment`、`Artifact`、`CapacityReservation`，[state-worker-deployment](../../models/state-worker-deployment.mmd)，[seq-uc04-worker-publish](../../models/seq-uc04-worker-publish.mmd) | F1 |
| FR-05 | UC-05 | [#35](https://github.com/wendaining/cloudlet/issues/35) | `Worker`、`Deployment`、`Route`、`Operation`，[state-worker-deployment](../../models/state-worker-deployment.mmd)，[seq-uc05-worker-activate](../../models/seq-uc05-worker-activate.mmd) | F1、F5 |
| FR-06 | UC-06 | [#36](https://github.com/wendaining/cloudlet/issues/36) | `Deployment`、`Operation`、`Route`，[state-worker-deployment](../../models/state-worker-deployment.mmd)，[seq-uc06-worker-failure](../../models/seq-uc06-worker-failure.mmd) | F5 |
| FR-07 | UC-07 | [#37](https://github.com/wendaining/cloudlet/issues/37) | `Route`、`Gateway`，[seq-uc07-gateway-route](../../models/seq-uc07-gateway-route.mmd) | F1 |
| FR-08 | UC-08 | [#38](https://github.com/wendaining/cloudlet/issues/38) | `DurableNamespace`、`DurableObject`、`Execution`，[seq-uc08-durable-object](../../models/seq-uc08-durable-object.mmd) | F2、F4 |
| FR-09 | UC-09 | [#39](https://github.com/wendaining/cloudlet/issues/39) | `DurableObject`、`Operation`，[seq-uc09-durable-object-concurrency](../../models/seq-uc09-durable-object-concurrency.mmd) | F2、F4 |
| FR-10 | UC-10 | [#40](https://github.com/wendaining/cloudlet/issues/40) | `Container`、`ContainerConfig`、`Execution`、`CapacityReservation`，[state-container-execution](../../models/state-container-execution.mmd)，[seq-uc10-container-start](../../models/seq-uc10-container-start.mmd) | F1、F3 |
| FR-11 | UC-11 | [#41](https://github.com/wendaining/cloudlet/issues/41) | `Volume`、`ContainerConfig`、`Execution`，[state-container-execution](../../models/state-container-execution.mmd)，[seq-uc11-container-volume](../../models/seq-uc11-container-volume.mmd) | F2 |
| FR-12 | UC-12 | [#42](https://github.com/wendaining/cloudlet/issues/42) | `Container`、`Execution`、`Route`、`CapacityReservation`，[state-container-execution](../../models/state-container-execution.mmd)，[seq-uc12-container-stop](../../models/seq-uc12-container-stop.mmd) | F2、F3 |
| FR-13 | UC-13 | [#43](https://github.com/wendaining/cloudlet/issues/43) | `BrowserSession`、`BrowserPage`、`Execution`，[state-browser-session](../../models/state-browser-session.mmd)，[seq-uc13-browser-session](../../models/seq-uc13-browser-session.mmd) | F3、F4 |
| FR-14 | UC-14 | [#44](https://github.com/wendaining/cloudlet/issues/44) | `BrowserSession`、`Artifact`，[state-browser-session](../../models/state-browser-session.mmd)，[seq-uc14-browser-screenshot](../../models/seq-uc14-browser-screenshot.mmd) | F4 |
| FR-15 | UC-15 | [#45](https://github.com/wendaining/cloudlet/issues/45) | `BrowserSession`、`Execution`、`CapacityReservation`，[state-browser-session](../../models/state-browser-session.mmd)，[seq-uc15-browser-close](../../models/seq-uc15-browser-close.mmd) | F2、F3 |
| FR-16 | UC-16 | [#46](https://github.com/wendaining/cloudlet/issues/46) | `Operation`、`Session`，[state-operation](../../models/state-operation.mmd)，[seq-uc16-cli-query](../../models/seq-uc16-cli-query.mmd) | F1、F2 |
| FR-17 | UC-17 | [#47](https://github.com/wendaining/cloudlet/issues/47) | `Operation`、`ProjectMember`，[seq-uc17-mcp](../../models/seq-uc17-mcp.mmd) | F1、F4 |
| NFR-01 | UC-18 | [#48](https://github.com/wendaining/cloudlet/issues/48) | `Project`、`ProjectMember`、`SecretVersion`、`Volume`、`Route`，[state-container-execution](../../models/state-container-execution.mmd) | F4 |
| NFR-02 | UC-19 | [#49](https://github.com/wendaining/cloudlet/issues/49) | `Operation`、`Deployment`、`Execution`，[state-worker-deployment](../../models/state-worker-deployment.mmd)，[state-operation](../../models/state-operation.mmd) | F2、F5 |
| NFR-03 | UC-20 | [#50](https://github.com/wendaining/cloudlet/issues/50) | `Container`、`Execution`、`Route`、`Gateway`，[state-container-execution](../../models/state-container-execution.mmd) | F2、F5 |
| NFR-04 | UC-21 | [#51](https://github.com/wendaining/cloudlet/issues/51) | `DurableNamespace`、`DurableObject`、`Deployment`（DO 交接行为未展开，当前为类级覆盖） | F2 |
| NFR-05 | UC-22 | [#52](https://github.com/wendaining/cloudlet/issues/52) | `CapacityReservation`、`ProjectQuota`，[state-container-execution](../../models/state-container-execution.mmd) | F3 |
| FR-18 | UC-23 | [#53](https://github.com/wendaining/cloudlet/issues/53) | `WebhookSubscription`、`WebhookEvent`、`Operation`，[seq-uc23-webhook](../../models/seq-uc23-webhook.mmd) | F6 |
| FR-19 | UC-24 | [#54](https://github.com/wendaining/cloudlet/issues/54) | `Operation`、`Worker`、`Container`、`BrowserSession`，[seq-uc24-dashboard](../../models/seq-uc24-dashboard.mmd) | F2、F5 |

## 模型元素反查

| 模型文件 | 类型 | 覆盖用例 | 对应需求 |
| --- | --- | --- | --- |
| [class-model](../../models/class-model.mmd) | 类图 | UC-01 至 UC-24 | FR-01 至 FR-19，NFR-01 至 NFR-05 |
| [state-worker-deployment](../../models/state-worker-deployment.mmd) | 状态图 | UC-04、UC-05、UC-06、UC-19 | FR-04、FR-05、FR-06、NFR-02 |
| [state-container-execution](../../models/state-container-execution.mmd) | 状态图 | UC-10、UC-11、UC-12、UC-18、UC-20、UC-22 | FR-10、FR-11、FR-12、NFR-01、NFR-03、NFR-05 |
| [state-browser-session](../../models/state-browser-session.mmd) | 状态图 | UC-13、UC-14、UC-15 | FR-13、FR-14、FR-15 |
| [state-operation](../../models/state-operation.mmd) | 状态图 | UC-16、UC-19 | FR-16、NFR-02 |
| [seq-uc01-login](../../models/seq-uc01-login.mmd) | 顺序图 | UC-01 | FR-01 |
| [seq-uc02-members](../../models/seq-uc02-members.mmd) | 顺序图 | UC-02 | FR-02 |
| [seq-uc03-resource-status](../../models/seq-uc03-resource-status.mmd) | 顺序图 | UC-03 | FR-03 |
| [seq-uc04-worker-publish](../../models/seq-uc04-worker-publish.mmd) | 顺序图 | UC-04 | FR-04 |
| [seq-uc05-worker-activate](../../models/seq-uc05-worker-activate.mmd) | 顺序图 | UC-05 | FR-05 |
| [seq-uc06-worker-failure](../../models/seq-uc06-worker-failure.mmd) | 顺序图 | UC-06 | FR-06 |
| [seq-uc07-gateway-route](../../models/seq-uc07-gateway-route.mmd) | 顺序图 | UC-07 | FR-07 |
| [seq-uc08-durable-object](../../models/seq-uc08-durable-object.mmd) | 顺序图 | UC-08 | FR-08 |
| [seq-uc09-durable-object-concurrency](../../models/seq-uc09-durable-object-concurrency.mmd) | 顺序图 | UC-09 | FR-09 |
| [seq-uc10-container-start](../../models/seq-uc10-container-start.mmd) | 顺序图 | UC-10 | FR-10 |
| [seq-uc11-container-volume](../../models/seq-uc11-container-volume.mmd) | 顺序图 | UC-11 | FR-11 |
| [seq-uc12-container-stop](../../models/seq-uc12-container-stop.mmd) | 顺序图 | UC-12 | FR-12 |
| [seq-uc13-browser-session](../../models/seq-uc13-browser-session.mmd) | 顺序图 | UC-13 | FR-13 |
| [seq-uc14-browser-screenshot](../../models/seq-uc14-browser-screenshot.mmd) | 顺序图 | UC-14 | FR-14 |
| [seq-uc15-browser-close](../../models/seq-uc15-browser-close.mmd) | 顺序图 | UC-15 | FR-15 |
| [seq-uc16-cli-query](../../models/seq-uc16-cli-query.mmd) | 顺序图 | UC-16 | FR-16 |
| [seq-uc17-mcp](../../models/seq-uc17-mcp.mmd) | 顺序图 | UC-17 | FR-17 |
| [seq-uc23-webhook](../../models/seq-uc23-webhook.mmd) | 顺序图 | UC-23 | FR-18 |
| [seq-uc24-dashboard](../../models/seq-uc24-dashboard.mmd) | 顺序图 | UC-24 | FR-19 |

## 覆盖检查

| 检查项 | 结果 |
| --- | --- |
| 需求条目 | 24 条，全部给出至少一个模型元素 |
| 分析类 | 23 个，覆盖成员角色与全部资源对象 |
| 状态图 | 4 个，覆盖 Worker 版本、容器执行、浏览器会话与操作记录 |
| 顺序图 | 19 个，每张对应一个用例 |
| 用例覆盖 | 24 个用例的系统内对象与成员角色在类图中都有对应类，核心用例有独立顺序图 |
| 异常路径 | Worker 发布失败、容器就绪失败、清理失败、浏览器导航超时、容量不足与恢复预算耗尽均有状态或顺序描述 |
| 取消路径 | 容器执行状态图的 `cancelled` 来自实现层 #122，不在 SRS v1.0 的 24 条需求内，未计入需求覆盖 |

NFR-04 的 DO 交接行为当前由类图中的 `DurableNamespace` 覆盖，未展开为独立状态图。
