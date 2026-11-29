package usage

import (
	"time"

	"github.com/ebe542/go-screen-time/internal/policy"
)

// WarningSnapshot contains the usage and bonuses for a local policy day.
type WarningSnapshot struct {
	At      time.Time
	Used    BudgetUsage
	Bonuses AppBonuses
}

// PredictBudgetStop returns the first budget stop through until, assuming
// continuous use. The time zone of at determines the local policy day.
func PredictBudgetStop(
	at, until time.Time,
	appID string,
	access policy.AppAccessPolicy,
	used BudgetUsage,
	bonuses AppBonuses,
) time.Time {
	for cursor := at; !cursor.After(until); {
		sharedLimit := access.SharedBudget.LimitFor(cursor)
		if sharedLimit >= 0 {
			const maxDuration = time.Duration(1<<63 - 1)
			sharedLimit += min(bonuses.Shared.availableAt(cursor), maxDuration-sharedLimit)
		}
		regular := remainingTime(sharedLimit, used.SharedRegular)
		if access.AppLimit != nil {
			regular = min(regular, remainingTime(access.AppLimit.Limit, used.AppRegular))
		}

		var appBonus time.Duration
		if bonuses.App.AppID == appID && cursor.Before(bonuses.App.ExpiresAt) {
			appBonus = remainingTime(bonuses.App.Granted, used.AppBonus)
		}
		if regular == 0 && appBonus == 0 {
			return cursor
		}
		if cursor.Equal(until) {
			break
		}

		midnight := nextPolicyMidnight(cursor)
		end := until
		for _, boundary := range []time.Time{midnight, bonuses.Shared.ExpiresAt, bonuses.App.ExpiresAt} {
			if boundary.After(cursor) && boundary.Before(end) {
				end = boundary
			}
		}

		allocation := Allocate(end.Sub(cursor), regular, appBonus)
		covered := allocation.Regular + allocation.AppBonus
		if covered < allocation.Actual {
			return cursor.Add(covered)
		}

		if end.Equal(midnight) {
			used = BudgetUsage{}
			bonuses = AppBonuses{}
		} else {
			used.SharedRegular += allocation.Regular
			used.AppRegular += allocation.Regular
			used.AppBonus += allocation.AppBonus
		}
		cursor = end
	}

	return time.Time{}
}
