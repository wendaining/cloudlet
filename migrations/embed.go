package migrations

import "embed"

//go:embed *.sql
var Files embed.FS

const Version int64 = 50 // 00050_resource_ownership.sql
