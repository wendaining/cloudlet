package migrations

import "embed"

//go:embed *.sql
var Files embed.FS

const Version int64 = 41 // 00041_worker_service_bindings.sql
