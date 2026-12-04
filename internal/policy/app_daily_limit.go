package policy

import "time"

// AppDailyLimit caps the daily usage of a single managed app.
type AppDailyLimit struct {
	Limit time.Duration
}

// AppLimitOverride stores a replacement for one child's app daily limit.
type AppLimitOverride struct {
	ChildID string
	AppID   string
	Limit   time.Duration
}

// Allows reports whether used is below the limit.
// A nil receiver means the app has no individual limit.
func (l *AppDailyLimit) Allows(used time.Duration) bool {
	return l == nil || used < l.Limit
}
