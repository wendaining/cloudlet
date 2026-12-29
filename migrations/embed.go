package migrations

import "embed"

//go:embed *.sql
var Files embed.FS

const Version int64 = 59 // 00059_work_commits.sql
