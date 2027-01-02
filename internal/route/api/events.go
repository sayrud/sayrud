package api

import (
	stdcontext "context"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/samber/lo"
	"github.com/sirupsen/logrus"
	"gorm.io/gorm"

	"github.com/wuhan005/sayrud/internal/collab"
	"github.com/wuhan005/sayrud/internal/context"
	"github.com/wuhan005/sayrud/internal/db"
	"github.com/wuhan005/sayrud/internal/dbutil"
	"github.com/wuhan005/sayrud/internal/dto"
	"github.com/wuhan005/sayrud/internal/eventstream"
	"github.com/wuhan005/sayrud/internal/i18n"
)

var Events eventsRoute

type eventsRoute struct{}

const (
	// maxEventWait is the longest time a request waits for new events.
	maxEventWait = 30
	// maxEventWaitsPerUser is the most long polls of a user waiting at the same time on this instance.
	maxEventWaitsPerUser = 10
)

// waitLimiter counts the waiting long polls of each user on this instance.
type waitLimiter struct {
	// mu protects the per-user long poll counts.
	mu sync.Mutex
	// counts maps each user ID to its number of active long polls.
	counts map[int64]int
	// Limit is the most waiting long polls of a user.
	Limit int
}

// EventWaits limits the waiting long polls of each user on this instance.
var EventWaits = &waitLimiter{counts: map[int64]int{}, Limit: maxEventWaitsPerUser}

func (l *waitLimiter) acquire(userID int64) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.counts[userID] >= l.Limit {
		return false
	}
	l.counts[userID]++
	return true
}

func (l *waitLimiter) release(userID int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.counts[userID]--; l.counts[userID] <= 0 {
		delete(l.counts, userID)
	}
}

// gormOf returns the database of the request.
func gormOf(tx dbutil.Transactor) *gorm.DB {
	gormDB, _ := tx.(*gorm.DB)
	return gormDB
}

// eventTableIDs returns the tables of the UIDs to filter the events by, the deleted ones included and the blank UIDs skipped.
// It returns *i18n.Error if there are too many or any is not a table of the project.
func eventTableIDs(ctx stdcontext.Context, project *db.Project, uids []string) ([]int64, error) {
	uids = lo.Uniq(lo.Compact(lo.Map(uids, func(s string, _ int) string { return strings.TrimSpace(s) })))
	if len(uids) == 0 {
		return nil, nil
	}
	if len(uids) > eventstream.MaxTables {
		return nil, i18n.Errorf("events::too_many_tables", eventstream.MaxTables)
	}
	ids, err := db.SLTables.ResolveUIDs(ctx, project.ID, uids)
	if err != nil {
		return nil, errors.Wrap(err, "resolve tables")
	}
	tableIDs := make([]int64, 0, len(uids))
	for _, uid := range uids {
		id, ok := ids[uid]
		if !ok {
			return nil, i18n.Errorf("events::table_not_found", uid)
		}
		tableIDs = append(tableIDs, id)
	}
	return tableIDs, nil
}

// eventsQuery parses the filters of the request, it writes the 400 response and returns false if any is invalid.
func eventsQuery(ctx context.Context, project *db.Project, user *db.User) (eventstream.Query, int, bool) {
	q := eventstream.Query{Limit: eventstream.DefaultLimit}
	if after := ctx.Query("after"); after == "" {
		q.FromHead = true
	} else {
		seq, err := eventstream.DecodeCursor(project.ID, after)
		if err != nil {
			_ = ctx.ApiError(http.StatusBadRequest, "events::invalid_cursor")
			return q, 0, false
		}
		q.After = seq
	}
	types, err := eventstream.ParseTypes(ctx.Query("types"))
	if err != nil {
		_ = ctx.ApiError(http.StatusBadRequest, "events::invalid_type")
		return q, 0, false
	}
	q.Types = types
	if q.TableIDs, err = eventTableIDs(ctx.Request().Context(), project, strings.Split(ctx.Query("tables"), ",")); err != nil {
		_ = ctx.ApiErrorFrom(http.StatusBadRequest, err)
		return q, 0, false
	}
	switch ctx.Query("agent") {
	case "":
	case "me":
		if !user.IsBot() {
			_ = ctx.ApiError(http.StatusBadRequest, "events::not_an_agent")
			return q, 0, false
		}
		q.BotID = user.ID
	default:
		_ = ctx.ApiError(http.StatusBadRequest, "events::invalid_agent")
		return q, 0, false
	}
	switch ctx.Query("excludeSelf") {
	case "", "false":
	case "true":
		q.ExcludeUserID = user.ID
	default:
		_ = ctx.ApiError(http.StatusBadRequest, "events::invalid_exclude_self")
		return q, 0, false
	}
	if raw := ctx.Query("limit"); raw != "" {
		limit, err := strconv.Atoi(raw)
		if err != nil || limit < 1 || limit > eventstream.MaxLimit {
			_ = ctx.ApiError(http.StatusBadRequest, "events::invalid_limit", eventstream.MaxLimit)
			return q, 0, false
		}
		q.Limit = limit
	}
	wait := 0
	if raw := ctx.Query("wait"); raw != "" {
		var err error
		if wait, err = strconv.Atoi(raw); err != nil || wait < 0 || wait > maxEventWait {
			_ = ctx.ApiError(http.StatusBadRequest, "events::invalid_wait", maxEventWait)
			return q, 0, false
		}
	}
	return q, wait, true
}

// stillAllowed checks the user still reads the project after waiting: enabled, with a valid token allowing the project and the events scope, and a member.
// It returns the *i18n.Error to respond with its status if not, the status is 0 for the other errors.
func stillAllowed(ctx context.Context, user *db.User, token *db.AccessToken, project *db.Project) (int, error) {
	c := ctx.Request().Context()
	latest, err := db.Users.GetByID(c, user.ID)
	if err != nil {
		if errors.Is(err, db.ErrUserNotFound) {
			return http.StatusUnauthorized, i18n.Errorf("auth::account_not_found")
		}
		return 0, errors.Wrap(err, "get user")
	}
	if latest.Disabled() {
		return http.StatusUnauthorized, i18n.Errorf("auth::account_disabled")
	}
	if token != nil {
		current, err := db.AccessTokens.GetByID(c, token.ID)
		if err != nil {
			if errors.Is(err, db.ErrAccessTokenNotFound) {
				return http.StatusUnauthorized, i18n.Errorf("auth::token_invalid")
			}
			return 0, errors.Wrap(err, "get token")
		}
		if current.Hash != token.Hash {
			return http.StatusUnauthorized, i18n.Errorf("auth::token_invalid")
		}
		if current.Expired(dbutil.Now()) {
			return http.StatusUnauthorized, i18n.Errorf("auth::token_expired")
		}
		if !current.HasScope(db.AccessTokenScopeEvents) {
			return http.StatusForbidden, i18n.Errorf("auth::token_scope_required", string(db.AccessTokenScopeEvents))
		}
		if !current.AllowsProject(project.ID) {
			return http.StatusForbidden, i18n.Errorf("auth::token_project_denied")
		}
		if latest.IsBot() {
			owner, err := db.Users.GetByID(c, latest.OwnerID)
			if err != nil && !errors.Is(err, db.ErrUserNotFound) {
				return 0, errors.Wrap(err, "get owner of bot")
			}
			if owner == nil || owner.Disabled() {
				return http.StatusUnauthorized, i18n.Errorf("auth::bot_owner_disabled")
			}
		}
	}
	_, _, key, err := projectRole(c, project, latest, token)
	if err != nil {
		return 0, err
	}
	if key != "" {
		return http.StatusForbidden, i18n.Errorf(key)
	}
	return 0, nil
}

// ListEvents
// @Summary Read the event stream of a project
// @Tags Events
// @Description Return the events after the cursor in commit order: the record and comment changes and the table deletions, for agents and integrations to follow the project.
// @Description Without after, the read starts from the current position and only returns newer events; every response carries next, pass it as after to continue. hasMore means read again at once.
// @Description With wait, the request waits up to that many seconds for new events when there are none (long polling), and returns an empty page on timeout.
// @Description A token needs the events scope. An expired cursor responds 410 with the current and the earliest positions in data.
// @Produce json
// @Param projectUID path string true "Project UID"
// @Param after query string false "Cursor to read after, from the current position if absent"
// @Param types query string false "Comma-separated event types, a prefix such as record.* matches the types of the records"
// @Param tables query string false "Comma-separated table UIDs, up to 50, the deleted tables included"
// @Param agent query string false "me: only the events addressed to the calling bot or about its tasks" Enums(me)
// @Param excludeSelf query bool false "Exclude the events written by the caller"
// @Param limit query int false "Number of events, 1 to 1000, 100 by default"
// @Param wait query int false "Seconds to wait for new events, 0 to 30, 0 by default"
// @Success 200 {object} dto.EventsResp
// @Failure 400 {string} string "Invalid cursor, type, table, limit or wait"
// @Failure 401 {string} string "Not signed in"
// @Failure 403 {string} string "Not a member, or the token lacks the events scope or the project"
// @Failure 404 {string} string "Project not found"
// @Failure 410 {object} dto.EventCursorExpiredData "The events after the cursor have been pruned"
// @Failure 429 {string} string "Too many waiting requests of the user"
// @Failure 500 {string} string "Internal server error"
// @ID listProjectEvents
// @Router /projects/{projectUID}/events [get]
func (eventsRoute) List(ctx context.Context, hub *collab.Hub, tx dbutil.Transactor, user *db.User, token *db.AccessToken, project *db.Project) error {
	c := ctx.Request().Context()
	q, wait, ok := eventsQuery(ctx, project, user)
	if !ok {
		return nil
	}
	select {
	case <-hub.Draining():
		wait = 0
	default:
	}

	var deadline <-chan time.Time
	if wait > 0 {
		timer := time.NewTimer(time.Duration(wait) * time.Second)
		defer timer.Stop()
		deadline = timer.C
	}
	waited, acquired := false, false
	defer func() {
		if acquired {
			EventWaits.release(user.ID)
		}
	}()
	var page *eventstream.Page
	for {
		var woken <-chan struct{}
		if wait > 0 {
			// Register before reading, so an event committed in between wakes this request.
			woken = hub.WaitEvents(project.ID)
		}
		var err error
		page, err = eventstream.Read(c, db.ProjectEvents, project.ID, q)
		switch {
		case errors.Is(err, eventstream.ErrCursorExpired):
			return ctx.ApiErrorData(http.StatusGone, dto.EventCursorExpiredData{
				Current:  eventstream.EncodeCursor(project.ID, page.Stream.LastSeq),
				Earliest: eventstream.EncodeCursor(project.ID, page.Stream.PrunedSeq),
			}, "events::cursor_expired")
		case errors.Is(err, eventstream.ErrInvalidCursor):
			return ctx.ApiError(http.StatusBadRequest, "events::invalid_cursor")
		case err != nil:
			logrus.WithContext(c).WithError(err).Error("Failed to read events")
			return ctx.ApiServerError()
		}
		if len(page.Events) > 0 || page.HasMore || wait == 0 {
			break
		}
		q.After, q.FromHead = page.Next, false
		if !acquired {
			if !EventWaits.acquire(user.ID) {
				ctx.ResponseWriter().Header().Set("Retry-After", "1")
				return ctx.ApiError(http.StatusTooManyRequests, "events::too_many_waits", EventWaits.Limit)
			}
			acquired = true
		}
		waited = true
		timedOut := false
		select {
		case <-woken:
		case <-deadline:
			timedOut = true
		case <-hub.Draining():
			timedOut = true
		case <-c.Done():
			return nil
		}
		if timedOut {
			break
		}
	}

	if waited {
		status, err := stillAllowed(ctx, user, token, project)
		if status != 0 {
			return ctx.ApiErrorFrom(status, err)
		}
		if err != nil {
			logrus.WithContext(c).WithError(err).Error("Failed to check access after waiting")
			return ctx.ApiServerError()
		}
	}
	renderer := &eventstream.Renderer{DB: gormOf(tx), Project: project, Tr: ctx.Tr}
	events, err := renderer.Render(c, page.Events)
	if err != nil {
		logrus.WithContext(c).WithError(err).Error("Failed to render events")
		return ctx.ApiServerError()
	}
	return ctx.ApiSuccess(dto.EventsResp{
		Events:  events,
		Next:    eventstream.EncodeCursor(project.ID, page.Next),
		HasMore: page.HasMore,
	})
}

// GetEvent
// @Summary Read an event of a project
// @Tags Events
// @Description Return a single event with the complete values of the changed fields, the ref of the record events in the stream.
// @Produce json
// @Param projectUID path string true "Project UID"
// @Param eventID path string true "Event ID"
// @Success 200 {object} dto.Event
// @Failure 401 {string} string "Not signed in"
// @Failure 403 {string} string "Not a member, or the token lacks the events scope or the project"
// @Failure 404 {string} string "Project or event not found, or the event has been pruned"
// @Failure 500 {string} string "Internal server error"
// @ID getProjectEvent
// @Router /projects/{projectUID}/events/{eventID} [get]
func (eventsRoute) Get(ctx context.Context, tx dbutil.Transactor, project *db.Project) error {
	c := ctx.Request().Context()
	seq, ok := eventstream.ParseEventID(project.UID, ctx.Param("eventID"))
	if !ok {
		return ctx.ApiError(http.StatusNotFound, "events::not_found")
	}
	event, err := db.ProjectEvents.Get(c, project.ID, seq)
	if err != nil {
		if errors.Is(err, db.ErrProjectEventNotFound) {
			return ctx.ApiError(http.StatusNotFound, "events::not_found")
		}
		logrus.WithContext(c).WithError(err).Error("Failed to get event")
		return ctx.ApiServerError()
	}
	renderer := &eventstream.Renderer{DB: gormOf(tx), Project: project, Tr: ctx.Tr, Full: true}
	events, err := renderer.Render(c, []*db.ProjectEvent{event})
	if err != nil {
		logrus.WithContext(c).WithError(err).Error("Failed to render event")
		return ctx.ApiServerError()
	}
	return ctx.ApiSuccess(events[0])
}
