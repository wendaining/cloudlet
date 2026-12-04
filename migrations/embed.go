package migrations

import "embed"

//go:embed *.sql
var Files embed.FS

const Version int64 = 36 // 00036_static_site_version_cleanup.sql
