# 全栈图片上传示例

示例由 Cloudlet 静态站点与一个应用容器组成。浏览器上传 PNG 或 JPEG，应用把原始图片写入 S3 兼容存储，把标识、类型、字节数和上传时间写入业务 PostgreSQL。刷新页面会重新读取数据库中的记录，并从对象存储加载图片。

示例用于隔离的课程环境。公开 API 允许访客上传和查看图片，每张最多 5 MiB，列表显示最近 50 张。只使用测试图片和专用数据库、存储桶。

## 准备

1. 按[本地开发](development.md)启动 Cloudlet。以项目所有者登录并准备一个测试项目。
2. 准备专用业务 PostgreSQL 和可通过 HTTPS 访问的 S3 兼容桶。应用数据库角色需能建立示例表并读写该表。桶凭据需能查询桶并读写、删除对象。两个服务均需从应用容器网络可达，证书须受镜像信任。
3. 在同一项目登记 PostgreSQL 绑定 `gallery-db` 和 S3 绑定 `gallery-assets`，各自使用该项目的 Secret 版本。参考[架构说明](architecture.md)和[管理 API 契约](../api/openapi.yaml)。Cloudlet 把凭据放入只读绑定文件，应用启动时读取绑定并验证依赖。
4. 把 `cmd/image-upload-example/site/config.js` 中的 `apiOrigin` 改为实际的容器 Gateway 来源。示例用 `http://image-api.localhost:8081`。静态站点对应来源为 `http://gallery.localhost:8081`。本地端口与实际开发实例保持一致。

## 部署

在仓库根目录构建应用镜像，并推送到 Cloudlet 可以拉取的镜像仓库。将变量 `IMAGE_REPO` 设为实际镜像仓库名。

```sh
docker build -t "$IMAGE_REPO:cloudlet-gallery" -f cmd/image-upload-example/Dockerfile .
docker push "$IMAGE_REPO:cloudlet-gallery"
docker image inspect --format '{{range .RepoDigests}}{{println .}}{{end}}' "$IMAGE_REPO:cloudlet-gallery"
```

使用上一步的不可变摘要创建应用容器。下文变量 `PROJECT` 是管理 API 下的项目完整地址，例如 `http://127.0.0.1:8080/api/v1/projects/<项目 ID>`，`COOKIE_JAR` 是用登录接口 `POST /api/v1/auth/login` 和 `curl --cookie-jar` 保存的本地会话文件。将 JSON 中的镜像替换为真实摘要。变更创建参数时使用新的幂等键。

```sh
curl --fail-with-body --cookie "$COOKIE_JAR" \
  -H 'Content-Type: application/json' -H 'Idempotency-Key: gallery-api-v1' \
  --json '{
    "name": "gallery-api",
    "image": "registry.example.org/cloudlet/gallery@sha256:<实际摘要>",
    "port": 8080,
    "hostname": "image-api.localhost",
    "health_check_path": "/readyz",
    "cpu_millis": 500,
    "memory_bytes": 268435456,
    "postgres_binding": "gallery-db",
    "s3_binding": "gallery-assets",
    "env": ["IMAGE_UPLOAD_ORIGIN=http://gallery.localhost:8081"]
  }' "$PROJECT/containers"
```

从仓库根目录打包静态界面。压缩包根目录应包含 `index.html`。

```sh
ARCHIVE=$(mktemp)
(
  cd cmd/image-upload-example/site
  python3 -m zipfile -c "$ARCHIVE" index.html app.js config.js style.css
)
curl --fail-with-body --cookie "$COOKIE_JAR" \
  -H 'Content-Type: application/zip' --data-binary "@$ARCHIVE" \
  "$PROJECT/sites/gallery/versions"
```

将上传响应的 `id` 设为 `VERSION_ID`，然后首次发布该站点。

```sh
curl --fail-with-body --cookie "$COOKIE_JAR" \
  --json '{"hostname":"gallery.localhost"}' \
  "$PROJECT/sites/gallery/versions/$VERSION_ID/publish"
```

## 验收

1. 用浏览器打开发布响应中的 `url`。选择一张 PNG 或 JPEG，提交后应显示图片。刷新后仍应显示。
2. 使用 `GET /images` 读取刚上传的 `id`、`content_type` 和 `size`。在业务 PostgreSQL 执行下面的查询，核对返回数据。
3. 在配置的 S3 桶中查看 `cloudlet-image-example/<图片 ID>`。下载对象并核对文件内容和字节数。

```sql
SELECT id, content_type, byte_size, created_at
FROM image_upload_example
ORDER BY created_at DESC, id DESC;
```

若对象存储写入失败，应用回滚元数据事务。若对象已写入且 PostgreSQL 明确回滚，应用删除该对象。提交结果不明确时，应用记录对象键并保留对象，以免误删实际已经提交的图片。发生此情况时，用日志中的对象键与数据库记录核对。
