package migrations

import "embed"

//go:embed *.sql
var Files embed.FS

const Version int64 = 31 // 00031_static_site_response_headers.sql
