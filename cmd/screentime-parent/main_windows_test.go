package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ebe542/go-screen-time/internal/control"
	"github.com/ebe542/go-screen-time/internal/usage"
)

func TestRunParentUsage(t *testing.T) {
	const childID = "S-1-5-21-100-200-300-1002"
	const pipe = `\\.\pipe\go-screen-time-observations-parent`
	const password = "test parent password"
	location := time.FixedZone("policy", 3600)
	day := time.Date(2026, time.December, 2, 0, 0, 0, 0, location)
	loginErr := errors.New("parent login failed")
	dialErr := errors.New("parent pipe could not be verified")
	fullExchange := []string{"dial", "password", "login", "usage", "close"}
	weekReport := make([]usage.DatedDailyUsage, 7)
	for i := range weekReport {
		weekReport[i].Date = day.AddDate(0, 0, i).Format(time.DateOnly)
	}
	weekReport[0].Actual = 3 * time.Minute
	weekReport[0].Apps = []usage.AppDailyUsage{{AppID: "writer", Actual: 3 * time.Minute}}
	for _, tt := range []struct {
		name      string
		date      string
		weekly    bool
		report    usage.DailyUsage
		dialErr   error
		loginErr  error
		wantError bool
		wantCalls []string
		wantText  []string
	}{
		{name: "invalid date", date: "2026-02-30", wantError: true},
		{name: "missing date", wantError: true},
		{name: "unverified service", date: "2026-12-02", dialErr: dialErr, wantError: true, wantCalls: []string{"dial"}},
		{name: "failed login", date: "2026-12-02", loginErr: loginErr, wantError: true, wantCalls: []string{"dial", "password", "login", "close"}},
		{name: "weekly login fails", date: "2026-12-02", weekly: true, loginErr: loginErr, wantError: true, wantCalls: []string{"dial", "password", "login", "close"}},
		{name: "empty day", date: "2026-12-02", wantCalls: fullExchange, wantText: []string{"2026-12-02", "0s"}},
		{name: "day with usage", date: "2026-12-02", wantCalls: fullExchange,
			report: usage.DailyUsage{Actual: 3 * time.Minute, Apps: []usage.AppDailyUsage{
				{AppID: "writer", Actual: 2 * time.Minute}, {AppID: "game", Actual: time.Minute},
			}},
			wantText: []string{"2026-12-02", "3m0s", "writer", "2m0s", "game", "1m0s"},
		},
		{name: "week with empty days", date: "2026-12-02", weekly: true,
			wantCalls: []string{"dial", "password", "login", "weekly usage", "close"},
			wantText: []string{
				"2026-12-02  Total: 3m0s", "writer  3m0s", "2026-12-03  Total: 0s",
				"2026-12-04  Total: 0s", "2026-12-05  Total: 0s", "2026-12-06  Total: 0s",
				"2026-12-07  Total: 0s", "2026-12-08  Total: 0s",
			},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var output bytes.Buffer
			var calls []string
			client := &testParentUsageClient{
				login: func(_ context.Context, got string) error {
					calls = append(calls, "login")
					if got != password {
						t.Error("login did not use the prompted password")
					}
					return tt.loginErr
				},
				read: func(_ context.Context, id string, date time.Time) (usage.DailyUsage, error) {
					calls = append(calls, "usage")
					if id != childID || !date.Equal(day) {
						t.Errorf("query = (%q, %v), want (%q, %v)", id, date, childID, day)
					}
					return tt.report, nil
				},
				readWeek: func(_ context.Context, id, date string) ([]usage.DatedDailyUsage, error) {
					calls = append(calls, "weekly usage")
					if id != childID || date != tt.date {
						t.Errorf("weekly query = (%q, %q), want (%q, %q)", id, date, childID, tt.date)
					}
					return weekReport, nil
				},
				close: func() { calls = append(calls, "close") },
			}
			args := []string{"-child", childID, "-date", tt.date}
			if tt.weekly {
				args = append(args, "-week")
			}
			err := runParentUsage(context.Background(), args, location, &output,
				func(_ context.Context, got string) (parentUsageClient, error) {
					calls = append(calls, "dial")
					if got != pipe {
						t.Errorf("parent pipe = %q, want %q", got, pipe)
					}
					if tt.dialErr != nil {
						return nil, tt.dialErr
					}
					return client, nil
				}, func() (string, error) {
					calls = append(calls, "password")
					return password, nil
				})
			if (err != nil) != tt.wantError || !slices.Equal(calls, tt.wantCalls) {
				t.Errorf("error = %v, calls = %v, want error = %t and calls = %v", err, calls, tt.wantError, tt.wantCalls)
			}
			if tt.wantError && output.Len() != 0 {
				t.Errorf("failed command printed a report: %q", output.String())
			}
			for _, text := range tt.wantText {
				if !strings.Contains(output.String(), text) {
					t.Errorf("output %q does not contain %q", output.String(), text)
				}
			}
		})
	}
}

func TestRunParentRules(t *testing.T) {
	const childID = "S-1-5-21-100-200-300-1002"
	loginErr := errors.New("parent login failed")
	for _, tt := range []struct {
		name      string
		extraArgs []string
		loginErr  error
		wantError bool
		wantCalls []string
	}{
		{name: "rules only", wantCalls: []string{"dial", "password", "login", "rules", "close"}},
		{name: "failed login", loginErr: loginErr, wantError: true, wantCalls: []string{"dial", "password", "login", "close"}},
		{name: "rules with week", extraArgs: []string{"-week"}, wantError: true},
		{name: "rules with date", extraArgs: []string{"-date", "2026-12-03"}, wantError: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var output bytes.Buffer
			var calls []string
			client := &testParentUsageClient{
				login: func(context.Context, string) error {
					calls = append(calls, "login")
					return tt.loginErr
				},
				readRules: func(_ context.Context, id string) (control.ChildRules, error) {
					calls = append(calls, "rules")
					if id != childID {
						t.Errorf("rules requested for %q, want %q", id, childID)
					}
					return control.ChildRules{
						ChildID: id,
						Apps:    []control.ChildAppRule{{ID: "writer", ExecutablePaths: []string{`C:\School\writer.exe`}}},
					}, nil
				},
				close: func() { calls = append(calls, "close") },
			}
			args := append([]string{"-child", childID, "-rules"}, tt.extraArgs...)
			err := runParentUsage(context.Background(), args, time.UTC, &output,
				func(context.Context, string) (parentUsageClient, error) {
					calls = append(calls, "dial")
					return client, nil
				}, func() (string, error) {
					calls = append(calls, "password")
					return "test parent password", nil
				})
			if (err != nil) != tt.wantError || !slices.Equal(calls, tt.wantCalls) {
				t.Fatalf("error = %v, calls = %v, want error = %t and calls = %v", err, calls, tt.wantError, tt.wantCalls)
			}
			if tt.wantError {
				if output.Len() != 0 {
					t.Errorf("failed command printed rules: %q", output.String())
				}
				return
			}
			var got control.ChildRules
			if err := json.Unmarshal(output.Bytes(), &got); err != nil {
				t.Fatalf("parse rules output: %v", err)
			}
			if got.ChildID != childID || len(got.Apps) != 1 || got.Apps[0].ID != "writer" ||
				!strings.Contains(output.String(), "\n  \"child_id\"") {
				t.Errorf("rules output = %q, want indented JSON with the child's writer rule", output.String())
			}
		})
	}
}

func TestRunParentSetAppLimit(t *testing.T) {
	const childID = "S-1-5-21-100-200-300-1002"
	const revision = "current-revision"
	for _, tt := range []struct {
		name         string
		args         []string
		updateErr    error
		wantError    bool
		wantConflict bool
		wantCalls    []string
	}{
		{name: "explicit zero", args: []string{"-minutes", "0"}, wantCalls: []string{"dial", "password", "login", "update", "close"}},
		{name: "missing minutes", wantError: true},
		{name: "conflict", args: []string{"-minutes", "0"}, updateErr: control.ErrChildRulesConflict,
			wantError: true, wantConflict: true, wantCalls: []string{"dial", "password", "login", "update", "close"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var output bytes.Buffer
			var calls []string
			client := &testParentUsageClient{
				login: func(context.Context, string) error {
					calls = append(calls, "login")
					return nil
				},
				updateLimit: func(_ context.Context, update control.AppLimitUpdate) (control.ChildRules, error) {
					calls = append(calls, "update")
					want := control.AppLimitUpdate{ChildID: childID, AppID: "writer", LimitMinutes: 0, ExpectedRevision: revision}
					if update != want {
						t.Errorf("update = %+v, want %+v", update, want)
					}
					return control.ChildRules{ChildID: childID, Revision: "new-revision"}, tt.updateErr
				},
				close: func() { calls = append(calls, "close") },
			}
			args := append([]string{"-child", childID, "-set-app-limit", "-app", "writer", "-revision", revision}, tt.args...)
			err := runParentUsage(context.Background(), args, time.UTC, &output,
				func(context.Context, string) (parentUsageClient, error) {
					calls = append(calls, "dial")
					return client, nil
				}, func() (string, error) {
					calls = append(calls, "password")
					return "test parent password", nil
				})
			if (err != nil) != tt.wantError || !slices.Equal(calls, tt.wantCalls) {
				t.Fatalf("error = %v, calls = %v, want error = %t and calls = %v", err, calls, tt.wantError, tt.wantCalls)
			}
			if tt.wantError {
				if output.Len() != 0 {
					t.Errorf("failed update printed rules: %q", output.String())
				}
				if tt.wantConflict && (!errors.Is(err, control.ErrChildRulesConflict) || !strings.Contains(err.Error(), "-rules")) {
					t.Errorf("conflict = %v, want the revision conflict and a hint to run -rules", err)
				}
				return
			}
			var got control.ChildRules
			if err := json.Unmarshal(output.Bytes(), &got); err != nil || got.ChildID != childID || got.Revision != "new-revision" {
				t.Errorf("updated rules = %+v, %v, want the child and new revision", got, err)
			}
		})
	}
}

func TestRunParentResetAppLimit(t *testing.T) {
	const childID = "S-1-5-21-100-200-300-1002"
	const revision = "current-revision"
	for _, tt := range []struct {
		name      string
		extraArgs []string
		conflict  bool
		wantCalls []string
	}{
		{name: "reset without minutes", wantCalls: []string{"dial", "password", "login", "reset", "close"}},
		{name: "reset with minutes", extraArgs: []string{"-minutes", "0"}},
		{name: "stale revision", conflict: true, wantCalls: []string{"dial", "password", "login", "reset", "close"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var output bytes.Buffer
			var calls []string
			client := &testParentUsageClient{
				login: func(context.Context, string) error {
					calls = append(calls, "login")
					return nil
				},
				resetLimit: func(_ context.Context, request control.AppLimitReset) (control.ChildRules, error) {
					calls = append(calls, "reset")
					want := control.AppLimitReset{ChildID: childID, AppID: "writer", ExpectedRevision: revision}
					if request != want {
						t.Errorf("reset = %+v, want %+v", request, want)
					}
					if tt.conflict {
						return control.ChildRules{}, control.ErrChildRulesConflict
					}
					return control.ChildRules{ChildID: childID, Revision: "restored-revision"}, nil
				},
				close: func() { calls = append(calls, "close") },
			}
			args := append([]string{"-child", childID, "-reset-app-limit", "-app", "writer", "-revision", revision}, tt.extraArgs...)
			err := runParentUsage(context.Background(), args, time.UTC, &output,
				func(context.Context, string) (parentUsageClient, error) {
					calls = append(calls, "dial")
					return client, nil
				}, func() (string, error) {
					calls = append(calls, "password")
					return "test parent password", nil
				})
			wantErr := tt.conflict || len(tt.extraArgs) != 0
			if (err != nil) != wantErr || !slices.Equal(calls, tt.wantCalls) {
				t.Fatalf("error = %v, calls = %v, want error = %t and calls = %v", err, calls, wantErr, tt.wantCalls)
			}
			if wantErr {
				if output.Len() != 0 {
					t.Errorf("failed reset printed rules: %q", output.String())
				}
				if tt.conflict && (!errors.Is(err, control.ErrChildRulesConflict) || !strings.Contains(err.Error(), "-rules")) {
					t.Errorf("conflict = %v, want revision conflict and a hint to run -rules", err)
				}
				return
			}
			var got control.ChildRules
			if err := json.Unmarshal(output.Bytes(), &got); err != nil || got.ChildID != childID || got.Revision != "restored-revision" {
				t.Errorf("reset output = %+v, %v, want the restored rules", got, err)
			}
		})
	}
}

func TestRunParentCreateAppRule(t *testing.T) {
	testRunParentAppRuleFile(t, "-create-app-rule", "create")
}

func TestRunParentEditAppRule(t *testing.T) {
	testRunParentAppRuleFile(t, "-edit-app-rule", "edit")
}

func testRunParentAppRuleFile(t *testing.T, option, action string) {
	t.Helper()
	const childID = "S-1-5-21-100-200-300-1002"
	const revision = "current-revision"
	const rule = `{"id":"writer","executable_paths":["C:\\School\\writer.exe"],"policy":{"weekday_windows":[{"start":"14:00","end":"24:00"}],"app_limit_minutes":15}}`
	for _, tt := range []struct {
		name      string
		input     string
		conflict  bool
		wantError bool
		wantCalls []string
	}{
		{name: "valid rule", input: rule, wantCalls: []string{"dial", "password", "login", action, "close"}},
		{name: "invalid JSON", input: `{"id":`, wantError: true},
		{name: "trailing JSON", input: rule + ` {}`, wantError: true},
		{name: "stale revision", input: rule, conflict: true, wantError: true,
			wantCalls: []string{"dial", "password", "login", action, "close"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "app-rule.json")
			if err := os.WriteFile(path, []byte(tt.input), 0o600); err != nil {
				t.Fatal(err)
			}
			var output bytes.Buffer
			var calls []string
			apply := func(operation, id, expectedRevision string, app control.AppRuleInput) (control.ChildRules, error) {
				calls = append(calls, operation)
				if id != childID || expectedRevision != revision || app.ID != "writer" ||
					!slices.Equal(app.ExecutablePaths, []string{`C:\School\writer.exe`}) || app.Policy == nil ||
					app.Policy.AppLimitMinutes == nil || *app.Policy.AppLimitMinutes != 15 ||
					!slices.Equal(app.Policy.WeekdayWindows, []control.ChildUsageWindow{{Start: "14:00", End: "24:00"}}) {
					t.Errorf("unexpected %s request: child = %q, revision = %q, app = %+v", operation, id, expectedRevision, app)
				}
				if tt.conflict {
					return control.ChildRules{}, control.ErrChildRulesConflict
				}
				return control.ChildRules{ChildID: childID, Revision: "new-revision"}, nil
			}
			client := &testParentUsageClient{
				login: func(context.Context, string) error {
					calls = append(calls, "login")
					return nil
				},
				createApp: func(_ context.Context, request control.ChildAppRuleCreate) (control.ChildRules, error) {
					return apply("create", request.ChildID, request.ExpectedRevision, request.App)
				},
				editApp: func(_ context.Context, request control.ChildAppRuleEdit) (control.ChildRules, error) {
					return apply("edit", request.ChildID, request.ExpectedRevision, request.App)
				},
				close: func() { calls = append(calls, "close") },
			}
			args := []string{"-child", childID, option, path, "-revision", revision}
			err := runParentUsage(context.Background(), args, time.UTC, &output,
				func(context.Context, string) (parentUsageClient, error) {
					calls = append(calls, "dial")
					return client, nil
				}, func() (string, error) {
					calls = append(calls, "password")
					return "test parent password", nil
				})
			if (err != nil) != tt.wantError || !slices.Equal(calls, tt.wantCalls) {
				t.Fatalf("error = %v, calls = %v, want error = %t and calls = %v", err, calls, tt.wantError, tt.wantCalls)
			}
			if tt.wantError {
				if output.Len() != 0 {
					t.Errorf("failed create printed rules: %q", output.String())
				}
				if tt.conflict && (!errors.Is(err, control.ErrChildRulesConflict) || !strings.Contains(err.Error(), "-rules")) {
					t.Errorf("conflict = %v, want a hint to run -rules", err)
				}
				return
			}
			var got control.ChildRules
			if err := json.Unmarshal(output.Bytes(), &got); err != nil || got.ChildID != childID || got.Revision != "new-revision" {
				t.Errorf("created rules = %+v, %v, want the child and new revision", got, err)
			}
		})
	}
}

func TestRunParentDeleteAppRule(t *testing.T) {
	const childID = "S-1-5-21-100-200-300-1002"
	for _, tt := range []struct {
		name string
		err  error
	}{
		{name: "delete"},
		{name: "stale revision", err: control.ErrChildRulesConflict},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var output bytes.Buffer
			var calls []string
			client := &testParentUsageClient{
				login: func(context.Context, string) error {
					calls = append(calls, "login")
					return nil
				},
				deleteApp: func(_ context.Context, request control.ChildAppRuleDelete) (control.ChildRules, error) {
					calls = append(calls, "delete")
					want := control.ChildAppRuleDelete{ChildID: childID, AppID: "game", ExpectedRevision: "current-revision"}
					if request != want {
						t.Errorf("delete request = %+v, want %+v", request, want)
					}
					return control.ChildRules{ChildID: childID, Revision: "new-revision"}, tt.err
				},
				close: func() { calls = append(calls, "close") },
			}
			err := runParentUsage(context.Background(), []string{
				"-child", childID, "-delete-app-rule", "-app", "game", "-revision", "current-revision",
			}, time.UTC, &output, func(context.Context, string) (parentUsageClient, error) {
				calls = append(calls, "dial")
				return client, nil
			}, func() (string, error) {
				calls = append(calls, "password")
				return "test parent password", nil
			})
			if want := []string{"dial", "password", "login", "delete", "close"}; !slices.Equal(calls, want) {
				t.Errorf("calls = %v, want %v", calls, want)
			}
			if tt.err != nil {
				if !errors.Is(err, tt.err) || !strings.Contains(err.Error(), "-rules") || output.Len() != 0 {
					t.Errorf("conflict = %v, output = %q, want conflict with a -rules hint and no JSON", err, output.String())
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var got control.ChildRules
			if err := json.Unmarshal(output.Bytes(), &got); err != nil || got.ChildID != childID || got.Revision != "new-revision" || len(got.Apps) != 0 {
				t.Errorf("delete output = %+v, %v, want the child and updated revision without the removed app", got, err)
			}
		})
	}
}

func TestRunParentGrantBonus(t *testing.T) {
	const childID = "S-1-5-21-100-200-300-1002"
	loginErr := errors.New("login failed")
	for _, tt := range []struct {
		name     string
		args     []string
		app      string
		loginErr error
		want     []string
		wantErr  bool
	}{
		{name: "shared", args: []string{"-minutes", "5"}, want: []string{"dial", "password", "login", "grant", "close"}},
		{name: "app", args: []string{"-app", "writer", "-minutes", "5"}, app: "writer", want: []string{"dial", "password", "login", "grant", "close"}},
		{name: "zero minutes", args: []string{"-minutes", "0"}, wantErr: true},
		{name: "missing minutes", wantErr: true},
		{name: "failed login", args: []string{"-minutes", "5"}, loginErr: loginErr, wantErr: true, want: []string{"dial", "password", "login", "close"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var output bytes.Buffer
			var calls []string
			client := &testParentUsageClient{
				login: func(context.Context, string) error {
					calls = append(calls, "login")
					return tt.loginErr
				},
				grantBonus: func(_ context.Context, request control.ParentBonusGrant) error {
					calls = append(calls, "grant")
					if want := (control.ParentBonusGrant{ChildID: childID, AppID: tt.app, Minutes: 5}); request != want {
						t.Errorf("grant = %+v, want %+v", request, want)
					}
					return nil
				},
				close: func() { calls = append(calls, "close") },
			}
			args := append([]string{"-child", childID, "-grant-bonus"}, tt.args...)
			err := runParentUsage(context.Background(), args, time.UTC, &output,
				func(context.Context, string) (parentUsageClient, error) {
					calls = append(calls, "dial")
					return client, nil
				}, func() (string, error) {
					calls = append(calls, "password")
					return "test parent password", nil
				})
			if (err != nil) != tt.wantErr || !slices.Equal(calls, tt.want) {
				t.Errorf("error = %v, calls = %v, want error = %t and calls = %v", err, calls, tt.wantErr, tt.want)
			}
			if tt.wantErr && output.Len() != 0 {
				t.Errorf("failed grant printed a confirmation: %q", output.String())
			}
		})
	}
}

type testParentUsageClient struct {
	login       func(context.Context, string) error
	read        func(context.Context, string, time.Time) (usage.DailyUsage, error)
	readWeek    func(context.Context, string, string) ([]usage.DatedDailyUsage, error)
	readRules   func(context.Context, string) (control.ChildRules, error)
	updateLimit func(context.Context, control.AppLimitUpdate) (control.ChildRules, error)
	resetLimit  func(context.Context, control.AppLimitReset) (control.ChildRules, error)
	createApp   func(context.Context, control.ChildAppRuleCreate) (control.ChildRules, error)
	editApp     func(context.Context, control.ChildAppRuleEdit) (control.ChildRules, error)
	deleteApp   func(context.Context, control.ChildAppRuleDelete) (control.ChildRules, error)
	close       func()
	grantBonus  func(context.Context, control.ParentBonusGrant) error
}

func (c *testParentUsageClient) Login(ctx context.Context, password string) error {
	return c.login(ctx, password)
}

func (c *testParentUsageClient) DailyUsage(ctx context.Context, childID string, day time.Time) (usage.DailyUsage, error) {
	return c.read(ctx, childID, day)
}

func (c *testParentUsageClient) WeeklyUsage(ctx context.Context, childID, startDate string) ([]usage.DatedDailyUsage, error) {
	return c.readWeek(ctx, childID, startDate)
}

func (c *testParentUsageClient) ChildRules(ctx context.Context, childID string) (control.ChildRules, error) {
	return c.readRules(ctx, childID)
}

func (c *testParentUsageClient) UpdateAppLimit(ctx context.Context, update control.AppLimitUpdate) (control.ChildRules, error) {
	return c.updateLimit(ctx, update)
}

func (c *testParentUsageClient) ResetAppLimit(ctx context.Context, request control.AppLimitReset) (control.ChildRules, error) {
	return c.resetLimit(ctx, request)
}

func (c *testParentUsageClient) CreateChildAppRule(ctx context.Context, request control.ChildAppRuleCreate) (control.ChildRules, error) {
	return c.createApp(ctx, request)
}

func (c *testParentUsageClient) EditChildAppRule(ctx context.Context, request control.ChildAppRuleEdit) (control.ChildRules, error) {
	return c.editApp(ctx, request)
}

func (c *testParentUsageClient) DeleteChildAppRule(ctx context.Context, request control.ChildAppRuleDelete) (control.ChildRules, error) {
	return c.deleteApp(ctx, request)
}

func (c *testParentUsageClient) GrantBonus(ctx context.Context, request control.ParentBonusGrant) error {
	return c.grantBonus(ctx, request)
}

func (c *testParentUsageClient) Close() error {
	c.close()
	return nil
}
