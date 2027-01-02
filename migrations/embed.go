package migrations

import "embed"

//go:embed *.sql
var Files embed.FS

const Version int64 = 61 // 00061_workspace_records.sql
