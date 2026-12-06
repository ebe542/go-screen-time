package observationpipe

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"time"

	"golang.org/x/sys/windows"

	"github.com/ebe542/go-screen-time/internal/control"
	"github.com/ebe542/go-screen-time/internal/usage"
)

type parentRequest struct {
	Action           string                `json:"action"`
	Password         string                `json:"password,omitempty"`
	ChildID          string                `json:"child_id,omitempty"`
	Day              time.Time             `json:"day,omitempty"`
	StartDate        string                `json:"start_date,omitempty"`
	AppID            string                `json:"app_id,omitempty"`
	LimitMinutes     *int64                `json:"limit_minutes,omitempty"`
	ExpectedRevision string                `json:"expected_revision,omitempty"`
	App              *control.AppRuleInput `json:"app,omitempty"`
	Minutes          int64                 `json:"minutes,omitempty"`
}

type parentResponse struct {
	Status string                  `json:"status"`
	Usage  *usage.DailyUsage       `json:"usage,omitempty"`
	Week   []usage.DatedDailyUsage `json:"week,omitempty"`
	Rules  *control.ChildRules     `json:"rules,omitempty"`
}

type ParentClient struct {
	conn         net.Conn
	verifyServer func() error
}

func newParentClient(conn net.Conn, verifyServer func() error) *ParentClient {
	return &ParentClient{conn: conn, verifyServer: verifyServer}
}

func (c *ParentClient) Login(ctx context.Context, password string) error {
	response, err := c.exchange(ctx, parentRequest{Action: "login", Password: password})
	if err != nil {
		return err
	}
	if response.Status != "ok" {
		return errors.New("parent login failed")
	}
	return nil
}

func (c *ParentClient) DailyUsage(
	ctx context.Context,
	childID string,
	day time.Time,
) (usage.DailyUsage, error) {
	response, err := c.exchange(ctx, parentRequest{
		Action: "daily_usage", ChildID: childID, Day: day,
	})
	if err != nil {
		return usage.DailyUsage{}, err
	}
	if response.Status == "login_required" {
		return usage.DailyUsage{}, control.ErrParentLoginRequired
	}
	if response.Status != "ok" || response.Usage == nil {
		return usage.DailyUsage{}, errors.New("parent usage request failed")
	}
	return *response.Usage, nil
}

// WeeklyUsage requests seven days starting on the given local calendar date.
func (c *ParentClient) WeeklyUsage(
	ctx context.Context,
	childID, startDate string,
) ([]usage.DatedDailyUsage, error) {
	response, err := c.exchange(ctx, parentRequest{
		Action:    "weekly_usage",
		ChildID:   childID,
		StartDate: startDate,
	})
	if err != nil {
		return nil, err
	}
	if response.Status == "login_required" {
		return nil, control.ErrParentLoginRequired
	}
	if response.Status != "ok" || len(response.Week) != 7 {
		return nil, errors.New("parent weekly usage request failed")
	}
	return response.Week, nil
}

// DialParent opens a connection to the GoScreenTime parent pipe.
func DialParent(ctx context.Context, name string) (*ParentClient, error) {
	return dialParent(ctx, name, queryServiceStatus)
}

func dialParent(
	ctx context.Context,
	name string,
	serviceStatus func() (uint32, bool, error),
) (*ParentClient, error) {
	sender, err := Dial(ctx, name)
	if err != nil {
		return nil, err
	}

	verify := func() error {
		return verifyServiceServer(sender.ServerPID, serviceStatus)
	}
	if err := verify(); err != nil {
		_ = sender.Close()
		return nil, err
	}
	return newParentClient(sender.conn, verify), nil
}

// Close closes the parent connection.
func (c *ParentClient) Close() error {
	return c.conn.Close()
}

func (c *ParentClient) exchange(ctx context.Context, request parentRequest) (parentResponse, error) {
	if c.verifyServer == nil {
		return parentResponse{}, errors.New("parent pipe server verifier required")
	}
	if err := c.verifyServer(); err != nil {
		return parentResponse{}, err
	}
	if err := writeFrame(ctx, c.conn, request); err != nil {
		return parentResponse{}, err
	}
	payload, err := readFrame(ctx, c.conn)
	if err != nil {
		return parentResponse{}, err
	}

	var response parentResponse
	if err := json.Unmarshal(payload, &response); err != nil {
		return parentResponse{}, errors.New("invalid parent response")
	}
	return response, nil
}

// ChildRules requests the active rules for one child.
func (c *ParentClient) ChildRules(ctx context.Context, childID string) (control.ChildRules, error) {
	response, err := c.exchange(ctx, parentRequest{Action: "child_rules", ChildID: childID})
	if err != nil {
		return control.ChildRules{}, err
	}
	switch response.Status {
	case "login_required":
		return control.ChildRules{}, control.ErrParentLoginRequired
	case "child_not_found":
		return control.ChildRules{}, control.ErrChildRulesNotFound
	case "ok":
		if response.Rules != nil && response.Rules.ChildID == childID {
			return *response.Rules, nil
		}
	}
	return control.ChildRules{}, errors.New("parent child rules request failed")
}

// ResetAppLimit restores the base limit and returns the updated child rules.
func (c *ParentClient) ResetAppLimit(
	ctx context.Context,
	request control.AppLimitReset,
) (control.ChildRules, error) {
	response, err := c.exchange(ctx, parentRequest{
		Action:           "reset_app_limit",
		ChildID:          request.ChildID,
		AppID:            request.AppID,
		ExpectedRevision: request.ExpectedRevision,
	})
	if err != nil {
		return control.ChildRules{}, err
	}

	switch response.Status {
	case "login_required":
		return control.ChildRules{}, control.ErrParentLoginRequired
	case "child_not_found":
		return control.ChildRules{}, control.ErrChildRulesNotFound
	case "rules_conflict":
		return control.ChildRules{}, control.ErrChildRulesConflict
	case "ok":
		if response.Rules != nil && response.Rules.ChildID == request.ChildID {
			return *response.Rules, nil
		}
	}
	return control.ChildRules{}, errors.New("parent app limit reset failed")
}

// UpdateAppLimit changes one app limit and returns the updated child rules.
func (c *ParentClient) UpdateAppLimit(
	ctx context.Context,
	update control.AppLimitUpdate,
) (control.ChildRules, error) {
	response, err := c.exchange(ctx, parentRequest{
		Action:           "update_app_limit",
		ChildID:          update.ChildID,
		AppID:            update.AppID,
		LimitMinutes:     &update.LimitMinutes,
		ExpectedRevision: update.ExpectedRevision,
	})
	if err != nil {
		return control.ChildRules{}, err
	}

	switch response.Status {
	case "login_required":
		return control.ChildRules{}, control.ErrParentLoginRequired
	case "child_not_found":
		return control.ChildRules{}, control.ErrChildRulesNotFound
	case "rules_conflict":
		return control.ChildRules{}, control.ErrChildRulesConflict
	case "ok":
		if response.Rules != nil && response.Rules.ChildID == update.ChildID {
			return *response.Rules, nil
		}
	}
	return control.ChildRules{}, errors.New("parent app limit update failed")
}

// CreateChildAppRule adds an app and returns the updated child rules.
func (c *ParentClient) CreateChildAppRule(
	ctx context.Context,
	request control.ChildAppRuleCreate,
) (control.ChildRules, error) {
	response, err := c.exchange(ctx, parentRequest{
		Action:           "create_child_app_rule",
		ChildID:          request.ChildID,
		ExpectedRevision: request.ExpectedRevision,
		App:              &request.App,
	})
	if err != nil {
		return control.ChildRules{}, err
	}
	switch response.Status {
	case "login_required":
		return control.ChildRules{}, control.ErrParentLoginRequired
	case "child_not_found":
		return control.ChildRules{}, control.ErrChildRulesNotFound
	case "rules_conflict":
		return control.ChildRules{}, control.ErrChildRulesConflict
	case "ok":
		if response.Rules != nil && response.Rules.ChildID == request.ChildID {
			return *response.Rules, nil
		}
	}
	return control.ChildRules{}, errors.New("parent app rule creation failed")
}

// DeleteChildAppRule removes a stored app and returns the updated child rules.
func (c *ParentClient) DeleteChildAppRule(
	ctx context.Context,
	request control.ChildAppRuleDelete,
) (control.ChildRules, error) {
	response, err := c.exchange(ctx, parentRequest{
		Action:           "delete_child_app_rule",
		ChildID:          request.ChildID,
		AppID:            request.AppID,
		ExpectedRevision: request.ExpectedRevision,
	})
	if err != nil {
		return control.ChildRules{}, err
	}

	switch response.Status {
	case "login_required":
		return control.ChildRules{}, control.ErrParentLoginRequired
	case "child_not_found":
		return control.ChildRules{}, control.ErrChildRulesNotFound
	case "rules_conflict":
		return control.ChildRules{}, control.ErrChildRulesConflict
	case "ok":
		if response.Rules != nil && response.Rules.ChildID == request.ChildID {
			return *response.Rules, nil
		}
	}
	return control.ChildRules{}, errors.New("parent app rule deletion failed")
}

// EditChildAppRule replaces a stored rule and returns the updated child rules.
func (c *ParentClient) EditChildAppRule(
	ctx context.Context,
	request control.ChildAppRuleEdit,
) (control.ChildRules, error) {
	response, err := c.exchange(ctx, parentRequest{
		Action:           "edit_child_app_rule",
		ChildID:          request.ChildID,
		ExpectedRevision: request.ExpectedRevision,
		App:              &request.App,
	})
	if err != nil {
		return control.ChildRules{}, err
	}

	switch response.Status {
	case "login_required":
		return control.ChildRules{}, control.ErrParentLoginRequired
	case "child_not_found":
		return control.ChildRules{}, control.ErrChildRulesNotFound
	case "rules_conflict":
		return control.ChildRules{}, control.ErrChildRulesConflict
	case "ok":
		if response.Rules != nil && response.Rules.ChildID == request.ChildID {
			return *response.Rules, nil
		}
	}
	return control.ChildRules{}, errors.New("parent app rule edit failed")
}

// GrantBonus adds time to the child's shared budget or one app.
func (c *ParentClient) GrantBonus(ctx context.Context, request control.ParentBonusGrant) error {
	response, err := c.exchange(ctx, parentRequest{
		Action:  "grant_bonus",
		ChildID: request.ChildID,
		AppID:   request.AppID,
		Minutes: request.Minutes,
	})
	if err != nil {
		return err
	}
	switch response.Status {
	case "ok":
		return nil
	case "login_required":
		return control.ErrParentLoginRequired
	case "child_not_found":
		return control.ErrChildRulesNotFound
	default:
		return errors.New("parent bonus grant failed")
	}
}

func serveParentConnection(
	ctx context.Context,
	conn net.Conn,
	session *control.ParentSession,
	now func() time.Time,
) error {
	return serveParentRequests(ctx, conn, func() (*control.ParentSession, error) {
		return session, nil
	}, now)
}

// ServeParent handles requests with a daily usage reader.
func (r *Receiver) ServeParent(
	ctx context.Context,
	login *control.ParentLogin,
	readDaily func(string, time.Time) (usage.DailyUsage, error),
	now func() time.Time,
) error {
	return r.ServeParentWithReports(ctx, login,
		control.NewParentUsageReports(nil, readDaily, nil), now)
}

// ServeParentWithReports handles requests from the authenticated Windows peer.
func (r *Receiver) ServeParentWithReports(
	ctx context.Context,
	login *control.ParentLogin,
	reports control.ParentUsageReports,
	now func() time.Time,
) error {
	handle, ok := r.conn.(interface{ Fd() uintptr })
	if !ok {
		return errors.New("parent pipe handle unavailable")
	}

	return serveParentRequests(ctx, r.conn, func() (*control.ParentSession, error) {
		peer, err := readPipePeer(windows.Handle(handle.Fd()))
		if err != nil {
			return nil, err
		}
		return control.NewParentSessionWithReports(peer.SID, login, reports), nil
	}, now)
}

func serveParentRequests(
	ctx context.Context,
	conn net.Conn,
	openSession func() (*control.ParentSession, error),
	now func() time.Time,
) error {
	var session *control.ParentSession
	for {
		payload, err := readFrame(ctx, conn)
		if err != nil {
			return err
		}

		if session == nil {
			session, err = openSession()
			if err != nil {
				return err
			}
		}

		var request parentRequest
		if err := json.Unmarshal(payload, &request); err != nil {
			return errors.New("invalid parent request")
		}

		response := parentResponse{Status: "invalid_request"}
		switch request.Action {
		case "login":
			response.Status = "login_failed"
			if session.Login(request.Password, now()) {
				response.Status = "ok"
			}
		case "daily_usage":
			if request.ChildID == "" || request.Day.IsZero() {
				break
			}
			report, err := session.DailyUsage(request.ChildID, request.Day)
			switch {
			case errors.Is(err, control.ErrParentLoginRequired):
				response.Status = "login_required"
			case err != nil:
				response.Status = "usage_unavailable"
			default:
				response = parentResponse{Status: "ok", Usage: &report}
			}
		case "weekly_usage":
			if request.ChildID == "" {
				break
			}
			week, err := session.WeeklyUsage(request.ChildID, request.StartDate)
			switch {
			case errors.Is(err, control.ErrParentLoginRequired):
				response.Status = "login_required"
			case err != nil:
				response.Status = "usage_unavailable"
			default:
				response = parentResponse{Status: "ok", Week: week}
			}
		case "child_rules":
			if request.ChildID == "" {
				break
			}

			rules, err := session.ChildRules(request.ChildID)
			switch {
			case errors.Is(err, control.ErrParentLoginRequired):
				response.Status = "login_required"
			case errors.Is(err, control.ErrChildRulesNotFound):
				response.Status = "child_not_found"
			case err != nil:
				response.Status = "rules_unavailable"
			default:
				response = parentResponse{Status: "ok", Rules: &rules}
			}
		case "update_app_limit":
			if request.ChildID == "" || request.AppID == "" ||
				request.ExpectedRevision == "" || request.LimitMinutes == nil {
				break
			}

			rules, err := session.UpdateAppLimit(control.AppLimitUpdate{
				ChildID:          request.ChildID,
				AppID:            request.AppID,
				LimitMinutes:     *request.LimitMinutes,
				ExpectedRevision: request.ExpectedRevision,
			})
			switch {
			case errors.Is(err, control.ErrParentLoginRequired):
				response.Status = "login_required"
			case errors.Is(err, control.ErrChildRulesNotFound):
				response.Status = "child_not_found"
			case errors.Is(err, control.ErrChildRulesConflict):
				response.Status = "rules_conflict"
			case err != nil:
				response.Status = "rules_unavailable"
			default:
				response = appLimitChangeResponse(rules, err)
			}
		case "reset_app_limit":
			if request.ChildID == "" || request.AppID == "" || request.ExpectedRevision == "" {
				break
			}

			rules, err := session.ResetAppLimit(control.AppLimitReset{
				ChildID:          request.ChildID,
				AppID:            request.AppID,
				ExpectedRevision: request.ExpectedRevision,
			})
			response = appLimitChangeResponse(rules, err)
		case "create_child_app_rule":
			if request.ChildID == "" || request.ExpectedRevision == "" || request.App == nil {
				break
			}

			rules, err := session.CreateChildAppRule(control.ChildAppRuleCreate{
				ChildID:          request.ChildID,
				ExpectedRevision: request.ExpectedRevision,
				App:              *request.App,
			})
			response = appLimitChangeResponse(rules, err)
		case "edit_child_app_rule":
			if request.ChildID == "" || request.ExpectedRevision == "" || request.App == nil {
				break
			}

			rules, err := session.EditChildAppRule(control.ChildAppRuleEdit{
				ChildID:          request.ChildID,
				ExpectedRevision: request.ExpectedRevision,
				App:              *request.App,
			})
			response = appLimitChangeResponse(rules, err)
		case "delete_child_app_rule":
			if request.ChildID == "" || request.AppID == "" || request.ExpectedRevision == "" {
				break
			}

			rules, err := session.DeleteChildAppRule(control.ChildAppRuleDelete{
				ChildID:          request.ChildID,
				AppID:            request.AppID,
				ExpectedRevision: request.ExpectedRevision,
			})
			response = appLimitChangeResponse(rules, err)
		case "grant_bonus":
			err := session.GrantBonus(control.ParentBonusGrant{
				ChildID: request.ChildID,
				AppID:   request.AppID,
				Minutes: request.Minutes,
			}, now())
			switch {
			case errors.Is(err, control.ErrParentLoginRequired):
				response.Status = "login_required"
			case errors.Is(err, control.ErrChildRulesNotFound):
				response.Status = "child_not_found"
			case err != nil:
				response.Status = "bonus_unavailable"
			default:
				response.Status = "ok"
			}
		}

		if err := writeFrame(ctx, conn, response); err != nil {
			return err
		}
	}
}

func appLimitChangeResponse(rules control.ChildRules, err error) parentResponse {
	switch {
	case errors.Is(err, control.ErrParentLoginRequired):
		return parentResponse{Status: "login_required"}
	case errors.Is(err, control.ErrChildRulesNotFound):
		return parentResponse{Status: "child_not_found"}
	case errors.Is(err, control.ErrChildRulesConflict):
		return parentResponse{Status: "rules_conflict"}
	case err != nil:
		return parentResponse{Status: "rules_unavailable"}
	default:
		return parentResponse{Status: "ok", Rules: &rules}
	}
}
