package collab

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"

	"github.com/cockroachdb/errors"
	"github.com/samber/lo"
	"gorm.io/gorm"

	"github.com/wuhan005/sayrud/internal/db"
	"github.com/wuhan005/sayrud/internal/dbutil"
	"github.com/wuhan005/sayrud/internal/routeutil"
)

const (
	// maxNotifications is the most records a user is told of by a write for the same reason, more of them are a bulk edit or an import.
	maxNotifications = 20
	// maxNotices is the most notifications told one by one to a user after a write.
	maxNotices = 3
	// noticeTextLength is the number of characters of the comment in a notice.
	noticeTextLength = 140
)

// MessageInbox tells a user that its notifications have changed, over the connections of ServeUser.
const MessageInbox = "INBOX"

// waitingStages are the stages of the tasks waiting for their requesters, the pending questions have notifications of their own.
var waitingStages = []db.TaskStage{db.TaskStageReview, db.TaskStageBlocked, db.TaskStageFailed}

type inboxData struct {
	// Notices are the new notifications, absent if they are only closed.
	Notices []*inboxNotice `json:"notices,omitempty"`
	// More is the number of the new notifications besides the notices.
	More int `json:"more,omitempty"`
}

// inboxNotice is a new notification as the texts to show at once.
type inboxNotice struct {
	// Type identifies the reason for the notification.
	Type db.NotificationType `json:"type"`
	// ProjectUID identifies the project containing the record.
	ProjectUID string `json:"projectUID"`
	// TableUID identifies the table containing the record.
	TableUID string `json:"tableUID"`
	// RecordUID identifies the record to open from the notification.
	RecordUID string `json:"recordUID"`
	// Title is the display title of the record.
	Title string `json:"title"`
	// Actor names the user or workflow that caused the notification, or is empty for the server.
	Actor string `json:"actor"`
	// Text is the beginning of the comment, empty if there is none.
	Text string `json:"text,omitempty"`
}

// notice is a notification to open with what it tells.
type notice struct {
	notification *db.Notification
	table        *db.SLTable
	record       *db.SLRecord
	comment      *db.SLRecordComment
}

type noticeKey struct {
	userID, recordID int64
	typ              db.NotificationType
}

// noticeCollector turns the events of a write transaction into the notifications of the people.
type noticeCollector struct {
	// ctx carries cancellation and deadlines for notification queries.
	ctx context.Context
	// tx is the transaction that produced the events.
	tx *gorm.DB
	// events holds the changes and inbox updates to send after commit.
	events *txEvents
	// store opens and closes notifications within the transaction.
	store db.NotificationsStore
	// notices maps each recipient, record, and type to the latest pending notification.
	notices map[noticeKey]*notice
	// keys records the order in which pending notifications were collected.
	keys []noticeKey
}

// notify opens the notifications for the events of the transaction, and closes the ones whose reasons are gone. The people are told after committing.
func (h *Hub) notify(ctx context.Context, tx *gorm.DB, e *txEvents) error {
	if e == nil || len(e.pending) == 0 {
		return nil
	}
	c := &noticeCollector{ctx: ctx, tx: tx, events: e, store: db.NewNotificationsStore(tx), notices: map[noticeKey]*notice{}}
	for _, p := range e.pending {
		var err error
		switch {
		case p.record != nil && p.record.Kind != RecordDeleted:
			err = c.recordWritten(p)
		case p.typ == db.EventAttentionResolved:
			err = c.closeComment(p.comment, db.NotificationAsked)
		case p.typ == db.EventCommentDeleted:
			err = c.closeComment(p.comment, db.NotificationMentioned)
		case p.comment != nil:
			err = c.commentWritten(p)
		}
		if err != nil {
			return errors.Wrap(err, "collect notifications")
		}
	}
	return errors.Wrap(c.open(), "open notifications")
}

func (c *noticeCollector) recordWritten(p *pendingEvent) error {
	fields, err := c.events.fieldsOf(c.ctx, c.tx, p.table)
	if err != nil {
		return err
	}
	created := p.record.Kind == RecordCreated
	changed := func(f *db.SLField) bool { return created || slices.Contains(p.record.Fields, f.UID) }

	// The fields with roles name the people of a task, who are told of its stage instead. The values coming with a new field are not new.
	if !p.origin.Writer().IsZero() {
		for _, f := range fields {
			if f.Type != db.MemberFieldType || f.Role != "" || c.events.newFields[f.UID] || !changed(f) {
				continue
			}
			for _, id := range lo.Without(memberIDsOf(p.record.Record.Data, f.UID), memberIDsOf(p.record.Previous, f.UID)...) {
				c.add(id, db.NotificationAssigned, p, p.record.Record, nil, "")
			}
		}
	}

	stageField := fields.ByRole(db.FieldRoleStage)
	if stageField == nil || !changed(stageField) || c.events.newFields[stageField.UID] {
		return nil
	}
	stage := db.TaskStage(textOf(p.record.Record.Data, stageField.UID))
	switch {
	case slices.Contains(waitingStages, stage):
		return c.addResponsible(db.NotificationWaiting, p, fields, p.record.Record, c.reportOf(p.record.Record), stage)
	case stage == db.TaskStageEnded:
		if err := c.addResponsible(db.NotificationEnded, p, fields, p.record.Record, c.reportOf(p.record.Record), stage); err != nil {
			return err
		}
	}
	if created {
		return nil
	}
	c.remove(func(n *db.Notification) bool {
		return n.SLRecordID == p.record.Record.ID && n.Type == db.NotificationWaiting
	})
	return c.close(db.CloseNotificationsOptions{SLRecordID: p.record.Record.ID, Types: []db.NotificationType{db.NotificationWaiting}})
}

func (c *noticeCollector) commentWritten(p *pendingEvent) error {
	attention := p.comment.Content().Attention
	author := p.origin.Writer()
	var record *db.SLRecord
	if len(p.comment.Mentions) > 0 || attention != nil {
		var err error
		if record, err = db.NewSLRecordsStore(c.tx).GetByID(c.ctx, p.comment.SLRecordID); err != nil {
			return err
		}
	}
	for _, id := range newlyMentioned(p.comment.Mentions, p.previous, author) {
		c.add(id, db.NotificationMentioned, p, record, p.comment, "")
	}
	// The ones no longer mentioned after an edit have nothing to read.
	for _, id := range newlyMentioned(p.previous, p.comment.Mentions, db.SLRecordWriter{}) {
		if err := c.close(db.CloseNotificationsOptions{UserID: id, CommentID: p.comment.ID, Types: []db.NotificationType{db.NotificationMentioned}}); err != nil {
			return err
		}
	}
	if p.typ != db.EventCommentCreated {
		return nil
	}
	if attention != nil {
		for _, id := range attention.AskedUserIDs {
			c.add(id, db.NotificationAsked, p, record, p.comment, "")
		}
		if len(attention.AskedUserIDs) == 0 {
			fields, err := c.events.fieldsOf(c.ctx, c.tx, p.table)
			if err != nil {
				return err
			}
			if err := c.addResponsible(db.NotificationAsked, p, fields, record, p.comment, ""); err != nil {
				return err
			}
		}
	}
	if author.UserID == 0 {
		return nil
	}
	// Whoever comments on the record has seen what is new there.
	return c.close(db.CloseNotificationsOptions{UserID: author.UserID, SLRecordID: p.comment.SLRecordID, Informational: true})
}

// closeComment closes the notifications of the type about the comment, also the ones opened by the same transaction.
func (c *noticeCollector) closeComment(comment *db.SLRecordComment, typ db.NotificationType) error {
	c.remove(func(n *db.Notification) bool { return n.CommentID == comment.ID && n.Type == typ })
	return c.close(db.CloseNotificationsOptions{CommentID: comment.ID, Types: []db.NotificationType{typ}})
}

// add opens a notification for the user, the writer is never told of its own.
func (c *noticeCollector) add(userID int64, typ db.NotificationType, p *pendingEvent, record *db.SLRecord, comment *db.SLRecordComment, stage db.TaskStage) {
	actor := p.origin.Writer()
	if userID == actor.UserID {
		return
	}
	key := noticeKey{userID: userID, recordID: record.ID, typ: typ}
	if _, ok := c.notices[key]; !ok {
		c.keys = append(c.keys, key)
	}
	n := &notice{table: p.table, record: record, comment: comment, notification: &db.Notification{
		UserID:          userID,
		SLRecordID:      record.ID,
		Type:            typ,
		SLTableID:       p.table.ID,
		ProjectID:       p.table.ProjectID,
		Stage:           stage,
		ActorUserID:     actor.UserID,
		ActorWorkflowID: actor.WorkflowID,
		CreatedAt:       dbutil.Now(),
	}}
	if comment != nil {
		n.notification.CommentID = comment.ID
	}
	c.notices[key] = n
}

// addResponsible opens a notification for who the task is for.
func (c *noticeCollector) addResponsible(typ db.NotificationType, p *pendingEvent, fields db.SLFieldList, record *db.SLRecord, comment *db.SLRecordComment, stage db.TaskStage) error {
	directory, err := c.events.directoryOf(c.ctx, c.tx)
	if err != nil {
		return err
	}
	for _, id := range taskOwners(directory, fields, record) {
		c.add(id, typ, p, record, comment, stage)
	}
	return nil
}

// taskOwners returns the people the task of the record is for: the requesters, or else the watchers, or else who created the record.
func taskOwners(directory *routeutil.Directory, fields db.SLFieldList, record *db.SLRecord) []int64 {
	var candidates [][]int64
	for _, role := range []db.FieldRole{db.FieldRoleRequester, db.FieldRoleWatchers} {
		if field := fields.ByRole(role); field != nil {
			candidates = append(candidates, memberIDsOf(record.Data, field.UID))
		}
	}
	for _, ids := range append(candidates, []int64{record.CreatedByID}) {
		if people := lo.Filter(ids, func(id int64, _ int) bool { return isPerson(directory, id) }); len(people) > 0 {
			return people
		}
	}
	return nil
}

// Responsible returns the people who can move the task of the record on: the ones asked by its pending question, or else the ones the task is for.
func Responsible(directory *routeutil.Directory, fields db.SLFieldList, record *db.SLRecord) []int64 {
	if record.Attention != nil {
		if asked := lo.Filter(record.Attention.AskedUserIDs, func(id int64, _ int) bool { return isPerson(directory, id) }); len(asked) > 0 {
			return asked
		}
	}
	return taskOwners(directory, fields, record)
}

// reportOf returns the last report about the record in the transaction, nil if there is none.
func (c *noticeCollector) reportOf(record *db.SLRecord) *db.SLRecordComment {
	for i := len(c.events.pending) - 1; i >= 0; i-- {
		if comment := c.events.pending[i].comment; comment != nil && comment.SLRecordID == record.ID && comment.Kind == db.SLRecordCommentKindReport {
			return comment
		}
	}
	return nil
}

func (c *noticeCollector) remove(match func(n *db.Notification) bool) {
	c.keys = lo.Reject(c.keys, func(key noticeKey, _ int) bool {
		if !match(c.notices[key].notification) {
			return false
		}
		delete(c.notices, key)
		return true
	})
}

func (c *noticeCollector) close(opts db.CloseNotificationsOptions) error {
	users, err := c.store.Close(c.ctx, opts)
	if err != nil {
		return err
	}
	for _, id := range users {
		c.events.tell(id)
	}
	return nil
}

// open saves the notifications of the people who are still in the project and want them.
func (c *noticeCollector) open() error {
	if len(c.keys) == 0 {
		return nil
	}
	directory, err := c.events.directoryOf(c.ctx, c.tx)
	if err != nil {
		return err
	}
	c.remove(func(n *db.Notification) bool { return !isPerson(directory, n.UserID) })
	reasonOf := func(userID int64, typ db.NotificationType) noticeKey { return noticeKey{userID: userID, typ: typ} }
	counts := lo.CountValuesBy(c.keys, func(key noticeKey) noticeKey { return reasonOf(key.userID, key.typ) })
	c.remove(func(n *db.Notification) bool { return counts[reasonOf(n.UserID, n.Type)] > maxNotifications })
	if len(c.keys) == 0 {
		return nil
	}
	store := db.NewSettingsStore(c.tx)
	settings, err := store.GetUsers(c.ctx, lo.Uniq(lo.Map(c.keys, func(key noticeKey, _ int) int64 { return key.userID })))
	if err != nil {
		return errors.Wrap(err, "get user settings")
	}
	c.remove(func(n *db.Notification) bool {
		return slices.Contains(settings[n.UserID].Notifications.Muted, n.Type)
	})
	if len(c.keys) == 0 {
		return nil
	}
	mail, err := store.GetMail(c.ctx)
	if err != nil {
		return errors.Wrap(err, "get mail settings")
	}
	system, err := store.GetSystem(c.ctx)
	if err != nil {
		return errors.Wrap(err, "get system settings")
	}
	for _, key := range c.keys {
		n := c.notices[key]
		if mail.Ready(system) {
			n.notification.EmailAt = settings[key.userID].Notifications.EmailAt(key.typ, n.notification.CreatedAt)
		}
		fields, err := c.events.fieldsOf(c.ctx, c.tx, n.table)
		if err != nil {
			return err
		}
		data := &inboxNotice{
			Type:      key.typ,
			TableUID:  n.table.UID,
			RecordUID: n.record.UID,
			Title:     directory.RecordTitle(fields, n.record),
			Actor:     directory.WriterName(n.notification.Actor()),
		}
		if c.events.project != nil {
			data.ProjectUID = c.events.project.UID
		}
		if n.comment != nil {
			data.Text = MentionText(n.comment.Body, directory.UserName, noticeTextLength)
		}
		c.events.tell(key.userID, data)
	}
	// Keep the order of locking the rows the same in all the transactions.
	keys := slices.Clone(c.keys)
	slices.SortFunc(keys, func(a, b noticeKey) int {
		return slices.Compare([]string{strconv.FormatInt(a.userID, 10), strconv.FormatInt(a.recordID, 10), string(a.typ)}, []string{strconv.FormatInt(b.userID, 10), strconv.FormatInt(b.recordID, 10), string(b.typ)})
	})
	return c.store.Notify(c.ctx, lo.Map(keys, func(key noticeKey, _ int) *db.Notification { return c.notices[key].notification }))
}

// isPerson reports whether the user is a member of the project and not a bot.
func isPerson(directory *routeutil.Directory, id int64) bool {
	user := directory.User(id)
	return user != nil && !user.IsBot() && directory.IsMember(id)
}

// textOf returns the text value of the field in the record data, empty if it is not one.
func textOf(data []byte, fieldUID string) string {
	values := map[string]json.RawMessage{}
	_ = json.Unmarshal(data, &values)
	var text string
	_ = json.Unmarshal(values[fieldUID], &text)
	return text
}

// MentionText returns the beginning of the comment body on a line, with the names of the mentioned users.
func MentionText(body string, nameOf func(id int64) string, limit int) string {
	text := MentionPattern.ReplaceAllStringFunc(body, func(token string) string {
		id, _ := strconv.ParseInt(MentionPattern.FindStringSubmatch(token)[1], 10, 64)
		if name := nameOf(id); name != "" {
			return "@" + name
		}
		return token
	})
	text = strings.Join(strings.Fields(text), " ")
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "…"
}

// notifyPeople tells the users of the committed transaction that their notifications have changed.
func (h *Hub) notifyPeople(e *txEvents) {
	if e == nil {
		return
	}
	for _, id := range e.toldOrder {
		notices := e.told[id]
		data := inboxData{Notices: notices}
		if len(notices) > maxNotices {
			data = inboxData{Notices: notices[:1], More: len(notices) - 1}
		}
		h.sendInbox(id, data)
	}
}

// NotifyInbox tells the user that its notifications have changed without new ones.
func (h *Hub) NotifyInbox(userID int64) {
	h.sendInbox(userID, inboxData{})
}

func (h *Hub) sendInbox(userID int64, data inboxData) {
	h.broadcastEvent(clusterEvent{Kind: clusterEventInbox, UserID: userID, Message: newMessage(MessageInbox, 0, data)})
}

// deliverInbox sends the message to the connections of the user on this instance.
func (h *Hub) deliverInbox(userID int64, message []byte) {
	for _, c := range h.clients(userRoom(userID)) {
		c.send(message)
	}
}
