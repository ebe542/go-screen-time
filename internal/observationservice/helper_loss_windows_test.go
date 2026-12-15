package observationservice

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/ebe542/go-screen-time/internal/control"
	"github.com/ebe542/go-screen-time/internal/managedapps"
	"github.com/ebe542/go-screen-time/internal/observationpipe"
	"github.com/ebe542/go-screen-time/internal/policy"
)

func TestSendHelperLossCloseRequest(t *testing.T) {
	const child = "S-1-5-21-100-200-300-1001"
	const otherChild = "S-1-5-21-100-200-300-1002"
	const unrestrictedChild = "S-1-5-21-100-200-300-1003"
	writer := managedapps.App{ID: "writer", ExecutablePaths: []string{`C:\School\writer.exe`}}
	registry, err := managedapps.NewRegistry([]managedapps.ChildProfile{
		{SID: child, Apps: []managedapps.App{
			{ID: "game", ExecutablePaths: []string{`C:\Games\game.exe`}, Policy: &policy.AppAccessPolicy{}},
			writer,
		}},
		{SID: otherChild, Apps: []managedapps.App{
			{ID: "other-game", ExecutablePaths: []string{`C:\Games\other.exe`}, Policy: &policy.AppAccessPolicy{}},
		}},
		{SID: unrestrictedChild, Apps: []managedapps.App{writer}},
	})
	if err != nil {
		t.Fatal(err)
	}

	pipeErr := errors.New("test broker pipe unavailable")
	for _, tt := range []struct {
		name     string
		sid      string
		sendErr  error
		wantApps []string
	}{
		{name: "select only timed apps of the disconnected child", sid: child, wantApps: []string{"game"}},
		{name: "propagate send failure", sid: child, sendErr: pipeErr, wantApps: []string{"game"}},
		{name: "skip child with no timed apps", sid: unrestrictedChild},
	} {
		t.Run(tt.name, func(t *testing.T) {
			lost := control.ObservationConnection{ID: 1, SID: tt.sid, SessionID: "12"}
			calls := 0
			err := sendHelperLossCloseRequest(context.Background(), registry, lost,
				func(_ context.Context, request observationpipe.HelperLossCloseRequest) error {
					calls++
					if request.ChildSID != lost.SID || request.SessionID != lost.SessionID ||
						!slices.Equal(request.AppIDs, tt.wantApps) {
						t.Errorf("request = %+v, want child %q, session %q, and apps %q",
							request, lost.SID, lost.SessionID, tt.wantApps)
					}
					return tt.sendErr
				})
			if !errors.Is(err, tt.sendErr) || (calls == 1) != (len(tt.wantApps) != 0) || calls > 1 {
				t.Errorf("error = %v, calls = %d, want error %v and send = %t", err, calls, tt.sendErr, len(tt.wantApps) != 0)
			}
		})
	}
}
