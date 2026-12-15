package migrations

import "embed"

//go:embed *.sql
var Files embed.FS

const Version int64 = 47 // 00047_work_checks.sql
