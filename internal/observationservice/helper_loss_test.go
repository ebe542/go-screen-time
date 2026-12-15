package observationservice

import (
	"slices"
	"testing"
	"time"

	"github.com/ebe542/go-screen-time/internal/control"
)

func TestHelperLossCloseSchedule(t *testing.T) {
	const child = "S-1-5-21-100-200-300-1001"
	const otherChild = "S-1-5-21-100-200-300-1002"
	lost := control.ObservationConnection{ID: 1, SID: child, SessionID: "12"}
	start := time.Date(2026, time.December, 14, 15, 0, 0, 0, time.UTC)

	for _, tt := range []struct {
		name      string
		recovered control.ObservationConnection
		wantClose bool
	}{
		{name: "helper stays offline", wantClose: true},
		{name: "confirmed replacement in same session", recovered: control.ObservationConnection{ID: 2, SID: child, SessionID: "12"}},
		{name: "other session cannot cancel", recovered: control.ObservationConnection{ID: 2, SID: child, SessionID: "13"}, wantClose: true},
		{name: "other account cannot cancel", recovered: control.ObservationConnection{ID: 2, SID: otherChild, SessionID: "12"}, wantClose: true},
		{name: "lost connection cannot cancel", recovered: lost, wantClose: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var schedule helperLossCloseSchedule
			schedule.schedule(lost, start)
			if got := schedule.takeDue(start.Add(5*time.Second - time.Millisecond)); len(got) != 0 {
				t.Fatalf("close requests before deadline = %v", got)
			}
			if tt.recovered.ID != 0 {
				schedule.confirmRecovery(tt.recovered)
			}
			var want []control.ObservationConnection
			if tt.wantClose {
				want = []control.ObservationConnection{lost}
			}
			if got := schedule.takeDue(start.Add(5 * time.Second)); !slices.Equal(got, want) {
				t.Errorf("close requests at deadline = %v, want %v", got, want)
			}
			if got := schedule.takeDue(start.Add(6 * time.Second)); len(got) != 0 {
				t.Errorf("repeated close requests = %v", got)
			}
		})
	}
}
