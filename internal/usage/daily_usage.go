package usage

import "time"

// AppDailyUsage reports recorded foreground time for one app.
type AppDailyUsage struct {
	AppID  string
	Actual time.Duration
}

// DailyUsage reports recorded foreground time for one child on one local day.
type DailyUsage struct {
	Actual time.Duration
	Apps   []AppDailyUsage
}

// DatedDailyUsage reports usage for a local calendar date in YYYY-MM-DD format.
type DatedDailyUsage struct {
	Date string
	DailyUsage
}
