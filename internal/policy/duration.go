package policy

import (
	"fmt"
	"time"
)

// MinutesDuration converts non-negative whole minutes to a duration.
func MinutesDuration(minutes int64) (time.Duration, error) {
	const maxMinutes = (1<<63 - 1) / int64(time.Minute)
	if minutes < 0 || minutes > maxMinutes {
		return 0, fmt.Errorf("minutes out of range: %d", minutes)
	}
	return time.Duration(minutes) * time.Minute, nil
}
