package migrations

import "embed"

//go:embed *.sql
var Files embed.FS

const Version int64 = 57 // 00057_work_plans.sql
