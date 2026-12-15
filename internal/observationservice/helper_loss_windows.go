package observationservice

import (
	"context"
	"fmt"

	"github.com/ebe542/go-screen-time/internal/control"
	"github.com/ebe542/go-screen-time/internal/managedapps"
	"github.com/ebe542/go-screen-time/internal/observationpipe"
)

func sendHelperLossCloseRequest(
	ctx context.Context,
	registry *managedapps.Registry,
	lost control.ObservationConnection,
	send func(context.Context, observationpipe.HelperLossCloseRequest) error,
) error {
	profile, found := registry.Profile(lost.SID)
	if !found {
		return nil
	}

	var appIDs []string
	for _, app := range profile.Apps {
		if app.Policy != nil && len(app.ExecutablePaths) != 0 {
			appIDs = append(appIDs, app.ID)
		}
	}
	if len(appIDs) == 0 {
		return nil
	}

	request := observationpipe.HelperLossCloseRequest{
		ChildSID:  lost.SID,
		SessionID: lost.SessionID,
		AppIDs:    appIDs,
	}
	if err := send(ctx, request); err != nil {
		return fmt.Errorf("send helper-loss close request: %w", err)
	}
	return nil
}
