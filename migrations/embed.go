package migrations

import "embed"

//go:embed *.sql
var Files embed.FS

const Version int64 = 43 // 00043_worker_deployment_manifest.sql
