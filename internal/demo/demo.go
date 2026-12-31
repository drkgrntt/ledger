// Package demo names the demo account, whose login is handed to strangers, so
// it is refused what could lock others out or reach the outside world. The ids
// are the ones scripts/demo-seed.sql creates.
package demo

import "github.com/google/uuid"

var (
	OrgID  = uuid.MustParse("de300000-0000-4000-8000-000000000001")
	UserID = uuid.MustParse("de300000-0000-4000-8000-000000000002")
)
