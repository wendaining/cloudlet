package migrations

import "embed"

//go:embed *.sql
var Files embed.FS

const Version int64 = 54 // 00054_work_task_knowledge.sql
