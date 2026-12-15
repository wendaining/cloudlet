package migrations

import "embed"

//go:embed *.sql
var Files embed.FS

const Version int64 = 56 // 00056_work_agent_contacts.sql
