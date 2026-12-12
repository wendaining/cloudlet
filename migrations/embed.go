package migrations

import "embed"

//go:embed *.sql
var Files embed.FS

const Version int64 = 37 // 00037_worker_deployment_secrets.sql
