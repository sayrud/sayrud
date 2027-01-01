package api

import (
	"net/http"

	"github.com/cockroachdb/errors"
	"github.com/samber/lo"
	"github.com/sirupsen/logrus"

	"github.com/wuhan005/sayrud/internal/collab"
	"github.com/wuhan005/sayrud/internal/context"
	"github.com/wuhan005/sayrud/internal/db"
	"github.com/wuhan005/sayrud/internal/dbutil"
	"github.com/wuhan005/sayrud/internal/dto"
	"github.com/wuhan005/sayrud/internal/form"
	"github.com/wuhan005/sayrud/internal/notify"
)

var Inbox inboxRoute

type inboxRoute struct{}

// maxUnreadRecords is the most unread records returned with the count.
const maxUnreadRecords = 1000

// List
// @Summary List the inbox of the signed-in user
// @Tags Inbox
// @Description Return the records of all the projects the user is told of: the pending questions, the tasks waiting for the user, the mentions, the assignments and the ended tasks.
// @Description The first two stay unread until the reason is gone, the others until the record is opened. What has been read is kept for 30 days.
// @Description The latest come first, after the ones needing an action among the unread.
// @Produce json
// @Param filter query string false "unread by default, or also what has been read: all, or only the mentions and the questions with mentioned" Enums(unread, all, mentioned)
// @Param limit query int false "Maximum number of records, defaults to 20 and at most 100"
// @Param offset query int false "Number of records to skip"
// @Success 200 {object} dto.InboxResp
// @Failure 401 {string} string "Not signed in"
// @Failure 500 {string} string "Internal server error"
// @ID listInbox
// @Router /inbox [get]
func (inboxRoute) List(ctx context.Context, tx dbutil.Transactor, user *db.User) error {
	c := ctx.Request().Context()
	filter := db.NotificationFilter(ctx.Query("filter"))
	records, total, err := db.Notifications.ListRecords(c, db.ListNotifiedRecordsOptions{UserID: user.ID, Filter: filter, Limit: pageLimit(ctx), Offset: max(ctx.QueryInt("offset"), 0)})
	if err != nil {
		logrus.WithContext(c).WithError(err).Error("Failed to list inbox records")
		return ctx.ApiServerError()
	}
	notifications, err := db.Notifications.ListByRecords(c, user.ID, lo.Map(records, func(r *db.NotifiedRecord, _ int) int64 { return r.SLRecordID }), filter)
	if err != nil {
		logrus.WithContext(c).WithError(err).Error("Failed to list notifications")
		return ctx.ApiServerError()
	}
	items, err := notify.Load(c, gormOf(tx), records, notifications)
	if err != nil {
		logrus.WithContext(c).WithError(err).Error("Failed to load inbox records")
		return ctx.ApiServerError()
	}

	resp := dto.InboxResp{Items: make([]*dto.InboxItem, 0, len(items)), Total: total, Users: []*dto.UserBrief{}, Workflows: []*dto.WorkflowName{}}
	var userIDs []int64
	workflows := map[int64]string{}
	refer := func(item *notify.Item, writer *db.SLRecordWriter) {
		if writer == nil {
			return
		}
		if writer.WorkflowID != 0 {
			workflows[writer.WorkflowID] = item.Directory.WorkflowName(writer.WorkflowID)
		} else {
			userIDs = append(userIDs, writer.UserID)
		}
	}
	for _, item := range items {
		inboxItem := dto.ToInboxItem(item)
		resp.Items = append(resp.Items, inboxItem)
		for _, reason := range inboxItem.Reasons {
			refer(item, reason.Actor)
			if reason.Comment == nil {
				continue
			}
			refer(item, &reason.Comment.Author)
			userIDs = append(userIDs, lo.Map(reason.Comment.Mentions, func(m db.CommentMention, _ int) int64 { return m.UserID })...)
			if attention := reason.Comment.Attention; attention != nil {
				userIDs = append(userIDs, attention.AskedUserIDs...)
				refer(item, attention.ResolvedBy)
			}
		}
	}
	users, err := db.Users.ListByIDs(c, lo.Uniq(userIDs))
	if err != nil {
		logrus.WithContext(c).WithError(err).Error("Failed to list users of the inbox")
		return ctx.ApiServerError()
	}
	briefs, err := userBriefs(ctx, users)
	if err != nil {
		logrus.WithContext(c).WithError(err).Error("Failed to list owners of the inbox bots")
		return ctx.ApiServerError()
	}
	for _, u := range users {
		resp.Users = append(resp.Users, briefs[u.ID])
	}
	for id, name := range workflows {
		resp.Workflows = append(resp.Workflows, &dto.WorkflowName{ID: id, Name: name})
	}
	return ctx.ApiSuccess(resp)
}

// Count
// @Summary Count the inbox of the signed-in user
// @Tags Inbox
// @Description Return the number of the records in the inbox, and the ones to report as read once they are opened.
// @Produce json
// @Success 200 {object} dto.InboxCountResp
// @Failure 401 {string} string "Not signed in"
// @Failure 500 {string} string "Internal server error"
// @ID countInbox
// @Router /inbox/count [get]
func (inboxRoute) Count(ctx context.Context, user *db.User) error {
	c := ctx.Request().Context()
	count, err := db.Notifications.CountRecords(c, user.ID)
	if err != nil {
		logrus.WithContext(c).WithError(err).Error("Failed to count inbox records")
		return ctx.ApiServerError()
	}
	unread, err := db.Notifications.ListUnread(c, user.ID, maxUnreadRecords)
	if err != nil {
		logrus.WithContext(c).WithError(err).Error("Failed to list unread records")
		return ctx.ApiServerError()
	}
	return ctx.ApiSuccess(dto.InboxCountResp{
		Count: count,
		Unread: lo.Map(unread, func(r *db.NotifiedRecord, _ int) *dto.InboxRecord {
			return &dto.InboxRecord{TableUID: r.TableUID, RecordUID: r.RecordUID}
		}),
	})
}

// Done
// @Summary Take records out of the inbox
// @Tags Inbox
// @Description Take a record out of the inbox of the signed-in user, or everything which needs no action. A record comes back with the next reason.
// @Accept json
// @Produce json
// @Param data body form.DoneInbox true "Record"
// @Success 204 "No Content"
// @Failure 401 {string} string "Not signed in"
// @Failure 500 {string} string "Internal server error"
// @ID doneInbox
// @Router /inbox/done [post]
func (inboxRoute) Done(ctx context.Context, hub *collab.Hub, user *db.User, f form.DoneInbox) error {
	c := ctx.Request().Context()
	opts := db.CloseNotificationsOptions{UserID: user.ID, Informational: f.Read || f.RecordUID == ""}
	if f.RecordUID != "" {
		record, err := inboxRecord(ctx, f)
		if err != nil {
			logrus.WithContext(c).WithError(err).Error("Failed to get inbox record")
			return ctx.ApiServerError()
		}
		if record == nil {
			// A deleted record is no longer in the inbox.
			return ctx.Status(http.StatusNoContent)
		}
		opts.SLRecordID = record.ID
	}
	closed, err := db.Notifications.Close(c, opts)
	if err != nil {
		logrus.WithContext(c).WithError(err).Error("Failed to close notifications")
		return ctx.ApiServerError()
	}
	if len(closed) > 0 {
		hub.NotifyInbox(user.ID)
	}
	return ctx.Status(http.StatusNoContent)
}

// inboxRecord returns the record of the form, nil if it does not exist. Its access is not checked, as only the notifications of the user are written.
func inboxRecord(ctx context.Context, f form.DoneInbox) (*db.SLRecord, error) {
	c := ctx.Request().Context()
	table, err := db.SLTables.GetByUID(c, f.TableUID)
	if errors.Is(err, db.ErrSLTableNotFound) {
		return nil, nil
	} else if err != nil {
		return nil, errors.Wrap(err, "get table")
	}
	records, err := db.SLRecords.ListByUIDs(c, table.ID, []string{f.RecordUID})
	if err != nil || len(records) == 0 {
		return nil, errors.Wrap(err, "list records")
	}
	return records[0], nil
}

// Serve
// @Summary Follow the inbox over WebSocket
// @Tags Inbox
// @Description Upgrade to WebSocket to be told when the inbox of the signed-in user changes, in any project.
// @Description Messages are JSON `{type, reqId, data}`. Client: PING. Server: HELLO, INBOX, PONG, ERROR.
// @Description INBOX has the new notifications in `notices`, and in `more` the number of the ones left out. Without them something is taken out, count again.
// @Success 101 "Switching Protocols"
// @Failure 401 {string} string "Not signed in"
// @ID followInbox
// @Router /inbox/ws [get]
func (inboxRoute) Serve(ctx context.Context, hub *collab.Hub, user *db.User) error {
	var sessionToken string
	if cookie, err := ctx.Request().Cookie(sessionCookieName); err == nil {
		sessionToken = cookie.Value
	}
	if err := hub.ServeUser(ctx.ResponseWriter(), ctx.Request().Request, user.ID, sessionToken, ctx.Locale()); err != nil {
		// The upgrader has written the error response.
		logrus.WithContext(ctx.Request().Context()).WithError(err).Warn("Failed to serve the WebSocket of the inbox")
	}
	return nil
}
