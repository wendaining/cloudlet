package migrations

import "embed"

//go:embed *.sql
var Files embed.FS

const Version int64 = 60 // 00060_member_cards.sql
