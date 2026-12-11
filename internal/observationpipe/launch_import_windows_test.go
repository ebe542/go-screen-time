package observationpipe

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestLaunchPolicyImportReplyWaitsForApply(t *testing.T) {
	const child = "S-1-5-21-100-200-300-1001"
	importErr := errors.New("test effective policy verification failed")

	for _, tt := range []struct {
		name string
		err  error
	}{
		{name: "verified import"},
		{name: "failed import", err: importErr},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			sender, receiver := connectTestPipe(t, ctx)
			started := make(chan map[string][]string, 1)
			release := make(chan struct{})
			served := make(chan error, 1)
			go func() {
				err := receiver.serveLaunchPolicyImportRequest(ctx, func(ctx context.Context) ([]byte, error) {
					return readFrame(ctx, receiver.conn)
				}, func(ctx context.Context, grants map[string][]string) error {
					started <- grants
					select {
					case <-release:
						return tt.err
					case <-ctx.Done():
						return ctx.Err()
					}
				})
				_ = receiver.Close()
				served <- err
			}()

			received := make(chan error, 1)
			go func() {
				received <- sender.buildLaunchPolicyGrants(ctx, map[string][]string{child: {"writer"}}, func() error {
					return nil
				})
			}()

			select {
			case grants := <-started:
				if ids := grants[child]; len(grants) != 1 || len(ids) != 1 || ids[0] != "writer" {
					t.Errorf("import received %v, want the writer grant", grants)
				}
			case <-ctx.Done():
				t.Fatal("import did not start")
			}
			select {
			case err := <-received:
				t.Fatalf("client completed before the import finished: %v", err)
			case <-time.After(100 * time.Millisecond):
			}
			close(release)

			var wantClientErr error
			if tt.err != nil {
				wantClientErr = ErrLaunchPolicyGrantsRejected
			}
			select {
			case err := <-received:
				if !errors.Is(err, wantClientErr) {
					t.Errorf("client error = %v, want %v", err, wantClientErr)
				}
			case <-ctx.Done():
				t.Fatal("client did not receive an import reply")
			}
			select {
			case err := <-served:
				if !errors.Is(err, tt.err) {
					t.Errorf("server error = %v, want %v", err, tt.err)
				}
			case <-ctx.Done():
				t.Fatal("server did not finish handling the import")
			}
		})
	}
}
