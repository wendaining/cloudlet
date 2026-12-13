# 项目失败通知

项目所有者可为每个项目设置一个 HTTPS 接收端。服务端使用现有平台密钥为每个订阅派生独立的 HMAC 密钥。项目成员可以查询投递结果。

## 配置和订阅

1. 执行 `make db-migrate` 升级到迁移 38。在启动管理服务的环境中设置 `CLOUDLET_WEBHOOK_ENDPOINTS`，用英文逗号分隔完整 HTTPS 地址。开发环境也可在 `.env.local` 配置。默认关闭。只允许管理员信任的接收端，避免在 URL 中放置凭据。所有管理实例应使用一致的名单和平台密钥。
2. 使用项目所有者的登录会话向 `/api/v1/projects/{projectID}/webhook` 发出 PUT 请求，Content-Type 为 `application/json`，正文例如 `{"endpoint":"https://events.example.org/cloudlet"}`。地址必须与名单完全一致，禁止用户信息和片段，不跟随重定向。
3. 将响应中 `key` 的 64 个 ASCII 字符作为接收端密钥，勿进行十六进制解码。请妥善保管。重复 PUT 同一地址会返回同一密钥。改变地址或 DELETE 会删除原订阅及全部历史，已发出的请求仍可能到达。

## 验签和重试

接收端读取 POST 原始字节。以下 Python 函数在解析 JSON 前校验请求头 `X-Cloudlet-Signature`。

```python
import hashlib
import hmac
import json

def verify(key, body, signature):
    mac = hmac.new(key.encode("ascii"), body, hashlib.sha256)
    if not hmac.compare_digest("sha256=" + mac.hexdigest(), signature):
        raise ValueError("invalid signature")
    return json.loads(body)
```

按项目和事件 id 去重，处理成功后返回 2xx。事件包含 id、project_id、kind、resource、created_at 和 summary。摘要不携带原始运行日志。

| kind | 触发条件 | resource |
| --- | --- | --- |
| deployment.failed | Worker 部署或激活、容器创建或更新操作进入失败终态 | 操作与资源名称或标识，激活时为部署 ID |
| container.exited | 活动容器非零退出或被 OOM 终止 | 容器 ID，每个执行去重 |
| capacity.exhausted | 预留时主机或项目容量不足 | 申请预留的执行 ID |

同一次发布可能同时触发容量和部署两类事件。平台先持久化再异步投递，单次超时 5 秒。失败后依次等待 5 秒、30 秒再试。发送进程意外中断后，30 秒租约到期可再次投递，同一事件 ID 保持不变。

GET 同一路径按时间倒序返回最近 100 条记录。attempts 是历次 HTTP 状态码，0 表示未取得响应或地址已不在允许名单。next_attempt 表示下一次可领取时间，为 null 时投递结束。示例 [0, 204] 表示第二次成功。关闭整个允许名单会暂停后台投递。

## 验收

运行 `go test -tags integration ./internal/controlplane -run '^TestWebhook$' -count=1`，需要 Docker。测试使用 PostgreSQL 和本机 TLS 接收端，检查权限、三类通知、签名、证书不受信任时的重试与耗尽。测试将等待时间推进到当前数据库时间。

人工复核时，使用服务信任的证书启动 HTTPS 接收端并订阅。先暂停接收端，发布含语法错误的 Worker，在首次失败后恢复接收端，核对签名、事件 ID 和 GET 返回的重试记录。再让已就绪的容器以非零退出码结束，检查对应容器 ID。将项目额度调至当前占用，再申请一个实例，检查容量通知。
