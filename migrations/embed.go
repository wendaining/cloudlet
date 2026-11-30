package migrations

import "embed"

//go:embed *.sql
var Files embed.FS

const Version int64 = 32 // 00032_static_site_domains.sql
