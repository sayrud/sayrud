package collab

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wuhan005/sayrud/internal/db"
	"github.com/wuhan005/sayrud/internal/routeutil"
)

const ownerField = "fldPerson0"

// newInboxFixture has the tasks with a requester and watchers, and an ordinary member field.
func newInboxFixture(t *testing.T) *attentionFixture {
	f := newAttentionFixture(t)
	label, member := "Owner", "member"
	multiple := map[string]interface{}{"multiple": true}
	f.commit(f.tasks,
		Action{Action: ActionAddField, FieldUID: ownerField, Field: &FieldAttrs{Label: &label, Type: &member, Metadata: multiple}},
		Action{Action: ActionAddField, FieldUID: roleField(db.FieldRoleRequester), Field: &FieldAttrs{Label: lo.ToPtr("Requester"), Type: &member, Role: db.FieldRoleRequester}},
		Action{Action: ActionAddField, FieldUID: roleField(db.FieldRoleWatchers), Field: &FieldAttrs{Label: lo.ToPtr("Watchers"), Type: &member, Metadata: multiple, Role: db.FieldRoleWatchers}},
	)
	return f
}

// setPeople sets the member fields of the record as the server, which tells nobody.
func (f *attentionFixture) setPeople(name string, values map[string][]*db.User) {
	f.t.Helper()
	f.commit(f.tasks, Action{Action: ActionSetRecord, RecordUID: recordUID(name), Values: lo.MapValues(values, func(users []*db.User, _ string) interface{} { return userValue(users...) })})
}

func userValue(users ...*db.User) []interface{} {
	return lo.Map(users, func(user *db.User, _ int) interface{} { return float64(user.ID) })
}

// inbox returns the open notifications of the user as "<record> <type>", the ones needing an action first.
func (f *attentionFixture) inbox(user *db.User) []string {
	f.t.Helper()
	store := db.NewNotificationsStore(f.db)
	records, total, err := store.ListRecords(f.ctx, db.ListNotifiedRecordsOptions{UserID: user.ID, Limit: 100})
	require.NoError(f.t, err)
	assert.Equal(f.t, int64(len(records)), total)
	out := []string{}
	for _, record := range records {
		list, err := store.ListByRecords(f.ctx, user.ID, []int64{record.SLRecordID}, db.NotificationFilterUnread)
		require.NoError(f.t, err)
		for _, n := range list {
			out = append(out, record.RecordUID[3:5]+" "+string(n.Type))
		}
	}
	return out
}

func (f *attentionFixture) comment(user *db.User, body string) *Comment {
	f.t.Helper()
	comment, err := f.hub.CreateComment(f.ctx, f.project, f.tasks, f.record("t1"), Origin{UserID: user.ID}, CommentOptions{Body: body})
	require.NoError(f.t, err)
	return comment
}

func TestMentionNotifications(t *testing.T) {
	f := newInboxFixture(t)
	mention := func(u *db.User) string { return fmt.Sprintf("<@%d>", u.ID) }
	comment := f.comment(f.ann, mention(f.ben)+" "+mention(f.ann)+" "+mention(f.bot)+" look")
	assert.Equal(t, []string{"t1 mentioned"}, f.inbox(f.ben))
	assert.Empty(t, f.inbox(f.ann), "nobody is told of what they do")
	assert.Empty(t, f.inbox(f.bot), "the bots read the events instead")

	// The later mentions merge into one, and the next one opens it again.
	f.comment(f.ann, mention(f.ben)+" again")
	assert.Equal(t, []string{"t1 mentioned"}, f.inbox(f.ben))
	f.comment(f.ben, "I see")
	assert.Empty(t, f.inbox(f.ben), "whoever comments has seen the record")
	edited, err := f.hub.UpdateComment(f.ctx, f.project, f.tasks, f.record("t1"), Origin{UserID: f.ann.ID}, comment.ID, mention(f.ben)+" edited")
	require.NoError(t, err)
	assert.Empty(t, f.inbox(f.ben), "mentioned before the edit")
	_, err = f.hub.UpdateComment(f.ctx, f.project, f.tasks, f.record("t1"), Origin{UserID: f.ann.ID}, edited.ID, mention(f.owner)+" edited")
	require.NoError(t, err)
	assert.Equal(t, []string{"t1 mentioned"}, f.inbox(f.owner))

	// The ones who left or whose record is deleted no longer see it.
	f.comment(f.ann, mention(f.ben))
	require.NoError(t, db.NewProjectMembersStore(f.db).Delete(f.ctx, f.project.ID, f.ben.ID))
	assert.Empty(t, f.inbox(f.ben))
	f.commit(f.tasks, Action{Action: ActionDeleteRecords, RecordUIDs: []string{recordUID("t1")}})
	assert.Empty(t, f.inbox(f.owner))
}

func TestAssignmentNotifications(t *testing.T) {
	f := newInboxFixture(t)
	assign := func(user *db.User, name string, fieldUID string, users ...*db.User) {
		t.Helper()
		require.NoError(t, f.as(user, db.ProjectRoleEditor, f.tasks, Action{Action: ActionSetRecord, RecordUID: recordUID(name), Values: map[string]interface{}{fieldUID: userValue(users...)}}))
	}
	assign(f.ann, "t1", ownerField, f.ann, f.ben, f.bot)
	assert.Equal(t, []string{"t1 assigned"}, f.inbox(f.ben))
	assert.Empty(t, f.inbox(f.ann))
	_, err := db.NewNotificationsStore(f.db).Close(f.ctx, db.CloseNotificationsOptions{UserID: f.ben.ID})
	require.NoError(t, err)
	assign(f.ann, "t1", ownerField, f.ben)
	assert.Empty(t, f.inbox(f.ben), "still assigned is not news")
	assign(f.ann, "t1", roleField(db.FieldRoleWatchers), f.ben)
	assert.Empty(t, f.inbox(f.ben), "the people of a task are told of its stage")
	f.setPeople("t2", map[string][]*db.User{ownerField: {f.ben}})
	assert.Empty(t, f.inbox(f.ben), "the server assigns nobody")

	// Bulk edits are not told one by one, and neither are the values coming with a new field.
	add := func(n int) []Action {
		return lo.Times(n, func(i int) Action {
			return Action{Action: ActionAddRecord, RecordUID: recordUID(fmt.Sprintf("n%d%d", n, i)), Values: map[string]interface{}{ownerField: userValue(f.ben)}}
		})
	}
	require.NoError(t, f.as(f.ann, db.ProjectRoleEditor, f.tasks, add(21)...))
	assert.Empty(t, f.inbox(f.ben))
	require.NoError(t, f.as(f.ann, db.ProjectRoleEditor, f.tasks, add(20)...))
	assert.Len(t, f.inbox(f.ben), 20)
	require.NoError(t, f.as(f.ann, db.ProjectRoleEditor, f.tasks,
		Action{Action: ActionAddField, FieldUID: "fldCopied0", Field: &FieldAttrs{Label: lo.ToPtr("Copied"), Type: lo.ToPtr("member")}},
		Action{Action: ActionAddRecord, RecordUID: recordUID("copy"), Values: map[string]interface{}{"fldCopied0": userValue(f.ben)}},
	))
	assert.Len(t, f.inbox(f.ben), 20)
}

func TestTaskNotifications(t *testing.T) {
	f := newInboxFixture(t)
	f.setPeople("t1", map[string][]*db.User{roleField(db.FieldRoleRequester): {f.ann}, roleField(db.FieldRoleWatchers): {f.ben}})
	report := func(status db.ReportStatus) {
		t.Helper()
		_, err := f.report(status, "report: "+string(status))
		require.NoError(t, err)
	}
	report(db.ReportProgress)
	assert.Empty(t, f.inbox(f.ann), "progress is on the board only")
	for _, status := range []db.ReportStatus{db.ReportReady, db.ReportBlocked} {
		report(status)
		assert.Equal(t, []string{"t1 waiting"}, f.inbox(f.ann), status)
	}
	assert.Empty(t, f.inbox(f.ben), "the task is for its requester")
	list, err := db.NewNotificationsStore(f.db).ListByRecords(f.ctx, f.ann.ID, []int64{f.record("t1").ID}, db.NotificationFilterUnread)
	require.NoError(t, err)
	assert.Equal(t, db.TaskStageBlocked, list[0].Stage)
	assert.NotZero(t, list[0].CommentID, "the report tells more")
	f.comment(f.ann, "try again")
	assert.Equal(t, []string{"t1 waiting"}, f.inbox(f.ann), "it needs an action until the task goes on")
	report(db.ReportProgress)
	assert.Empty(t, f.inbox(f.ann))

	// A question is told to the ones asked, or else like the task, and closed with it.
	f.ask("Which plan?", planInput())
	assert.Equal(t, []string{"t1 asked"}, f.inbox(f.ann))
	input := planInput()
	input.AskedUserIDs = []int64{f.ben.ID}
	question := f.ask("Which one now?", input)
	assert.Empty(t, f.inbox(f.ann), "replaced")
	assert.Equal(t, []string{"t1 asked"}, f.inbox(f.ben))
	_, err = f.answer(f.ben, question, "", "a")
	require.NoError(t, err)
	assert.Empty(t, f.inbox(f.ben))

	report(db.ReportReady)
	report(db.ReportEnded)
	assert.Equal(t, []string{"t1 ended"}, f.inbox(f.ann), "nothing to review any more")
	report(db.ReportReady)
	assert.Equal(t, []string{"t1 waiting", "t1 ended"}, f.inbox(f.ann))

	// An import or a bulk edit is not told one by one.
	bulk := func(prefix string, n int) {
		t.Helper()
		f.commit(f.tasks, lo.Times(n, func(i int) Action {
			return Action{Action: ActionAddRecord, RecordUID: recordUID(fmt.Sprintf("%s%d", prefix, i)), Values: map[string]interface{}{
				roleField(db.FieldRoleStage): string(db.TaskStageReview), roleField(db.FieldRoleRequester): userValue(f.ben),
			}}
		})...)
	}
	bulk("a", 21)
	assert.Empty(t, f.inbox(f.ben))
	bulk("b", 2)
	assert.Len(t, f.inbox(f.ben), 2)
	_, err = db.NewNotificationsStore(f.db).Close(f.ctx, db.CloseNotificationsOptions{UserID: f.ben.ID})
	require.NoError(t, err)

	// Without a requester the watchers are told, then who created the record.
	f.setPeople("t1", map[string][]*db.User{roleField(db.FieldRoleRequester): {}})
	report(db.ReportFailed)
	assert.Empty(t, f.task("t1")[db.FieldRoleOutcome])
	assert.Empty(t, f.inbox(f.ben), "the stage has no option failed here")
	report(db.ReportBlocked)
	assert.Equal(t, []string{"t1 waiting"}, f.inbox(f.ben))
	require.NoError(t, f.as(f.ann, db.ProjectRoleEditor, f.tasks, Action{Action: ActionAddRecord, RecordUID: recordUID("t8"), Values: map[string]interface{}{}}))
	_, err = f.reportAs(Origin{UserID: f.bot.ID}, f.tasks, "t8", "done", db.CommentReport{Status: db.ReportReady})
	require.NoError(t, err)
	assert.Contains(t, f.inbox(f.ann), "t8 waiting")
}

func TestResponsible(t *testing.T) {
	f := newInboxFixture(t)
	gone := f.human("Gone")
	require.NoError(t, f.db.Model(&db.SLRecord{}).Where("uid = ?", recordUID("t1")).Update("created_by_id", f.ann.ID).Error)
	requester, watchers := roleField(db.FieldRoleRequester), roleField(db.FieldRoleWatchers)
	responsible := func(asked ...*db.User) []int64 {
		t.Helper()
		record := f.record("t1")
		if asked != nil {
			record.Attention = &db.RecordAttention{CommentID: 1, AskedUserIDs: lo.Map(asked, func(u *db.User, _ int) int64 { return u.ID })}
		}
		fields, err := db.NewSLFieldsStore(f.db).ListByTableID(f.ctx, f.tasks.ID)
		require.NoError(t, err)
		directory, err := routeutil.LoadDirectory(f.ctx, f.db, f.project.ID)
		require.NoError(t, err)
		return Responsible(directory, fields, record)
	}

	assert.Equal(t, []int64{f.ann.ID}, responsible(), "who created it")
	f.setPeople("t1", map[string][]*db.User{watchers: {f.bot, f.ben, f.ann}})
	assert.Equal(t, []int64{f.ben.ID, f.ann.ID}, responsible())
	members := db.NewProjectMembersStore(f.db)
	require.NoError(t, members.Set(f.ctx, f.project.ID, gone.ID, db.ProjectRoleEditor))
	f.setPeople("t1", map[string][]*db.User{requester: {gone}})
	assert.Equal(t, []int64{gone.ID}, responsible())
	require.NoError(t, members.Delete(f.ctx, f.project.ID, gone.ID))
	assert.Equal(t, []int64{f.ben.ID, f.ann.ID}, responsible(), "the requester has left the project")
	f.setPeople("t1", map[string][]*db.User{requester: {f.ann}})
	assert.Equal(t, []int64{f.ann.ID}, responsible())
	assert.Equal(t, []int64{f.ben.ID}, responsible(f.ben, gone))
	assert.Equal(t, []int64{f.ann.ID}, responsible(gone), "nobody asked is left")
	assert.Equal(t, []int64{f.ann.ID}, responsible([]*db.User{}...), "anyone can answer")
}

func TestNotificationSettings(t *testing.T) {
	f := newInboxFixture(t)
	settings := db.NewSettingsStore(f.db)
	save := func(muted, noEmail []db.NotificationType, frequency string) {
		t.Helper()
		s := db.DefaultUserSettings()
		s.Notifications = db.NotificationSettings{Muted: muted, NoEmail: noEmail, EmailFrequency: frequency}
		require.NoError(t, settings.SaveUser(f.ctx, f.ben.ID, s))
	}
	mention := func() *db.Notification {
		t.Helper()
		f.comment(f.ann, fmt.Sprintf("<@%d> hi", f.ben.ID))
		list, err := db.NewNotificationsStore(f.db).ListByRecords(f.ctx, f.ben.ID, []int64{f.record("t1").ID}, db.NotificationFilterUnread)
		require.NoError(t, err)
		if len(list) == 0 {
			return nil
		}
		return list[0]
	}
	save([]db.NotificationType{db.NotificationMentioned}, []db.NotificationType{}, db.EmailSoon)
	assert.Nil(t, mention())
	save([]db.NotificationType{}, []db.NotificationType{}, db.EmailSoon)
	assert.Nil(t, mention().EmailAt, "no mail server")

	mail := db.DefaultMailSettings()
	mail.Enabled, mail.Host, mail.FromAddress = true, "smtp.example.com", "sayrud@example.com"
	require.NoError(t, settings.SaveMail(f.ctx, mail))
	assert.Nil(t, mention().EmailAt, "nothing to link to")
	system := db.DefaultSystemSettings()
	system.ExternalURL = "https://sayrud.example.com"
	require.NoError(t, settings.SaveSystem(f.ctx, system))
	first := mention().EmailAt
	require.NotNil(t, first)
	assert.WithinDuration(t, time.Now().Add(2*time.Minute), *first, 10*time.Second)
	save([]db.NotificationType{}, []db.NotificationType{}, db.EmailDaily)
	assert.Equal(t, first.UnixMilli(), mention().EmailAt.UnixMilli(), "an open one keeps the time it is due")
	f.comment(f.ben, "seen")
	assert.WithinDuration(t, time.Now().Add(24*time.Hour), *mention().EmailAt, 10*time.Second)
	f.comment(f.ben, "seen")
	save([]db.NotificationType{}, []db.NotificationType{db.NotificationMentioned}, db.EmailSoon)
	assert.Nil(t, mention().EmailAt)
	f.comment(f.ben, "seen")
	save([]db.NotificationType{}, []db.NotificationType{}, db.EmailNever)
	assert.Nil(t, mention().EmailAt)
}

func TestUserConnection(t *testing.T) {
	f := newInboxFixture(t)
	connect := func(user *db.User) *websocket.Conn {
		t.Helper()
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _ = f.hub.ServeUser(w, r, user.ID, "", nil) }))
		t.Cleanup(server.Close)
		conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
		require.NoError(t, err)
		t.Cleanup(func() { _ = conn.Close() })
		readClusterMessage(t, conn, MessageHello)
		return conn
	}
	next := func(conn *websocket.Conn) inboxData {
		t.Helper()
		var data inboxData
		require.NoError(t, json.Unmarshal(readClusterMessage(t, conn, MessageInbox).Data, &data))
		return data
	}
	conn := connect(f.ben)
	f.comment(f.ann, fmt.Sprintf("<@%d> **look** here", f.ben.ID))
	assert.Equal(t, inboxData{Notices: []*inboxNotice{{
		Type: db.NotificationMentioned, ProjectUID: f.project.UID, TableUID: f.tasks.UID, RecordUID: recordUID("t1"), Title: "t1", Actor: "Ann", Text: "@Ben **look** here",
	}}}, next(conn))
	f.comment(f.ben, "done")
	assert.Equal(t, inboxData{}, next(conn), "closing one tells to count again")

	assign := lo.Times(5, func(i int) Action {
		return Action{Action: ActionAddRecord, RecordUID: recordUID(fmt.Sprintf("m%d", i)), Values: map[string]interface{}{ownerField: userValue(f.ben)}}
	})
	require.NoError(t, f.as(f.ann, db.ProjectRoleEditor, f.tasks, assign...))
	data := next(conn)
	assert.Len(t, data.Notices, 1)
	assert.Equal(t, 4, data.More)

	// The connection only listens, and closes with the access of the user.
	require.NoError(t, conn.WriteJSON(Message{Type: MessagePing, ReqID: 5}))
	assert.Equal(t, int64(5), readClusterMessage(t, conn, MessagePong).ReqID)
	f.hub.DisconnectUser(f.ben.ID)
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, _, err := conn.ReadMessage()
	assert.True(t, websocket.IsCloseError(err, websocket.CloseNormalClosure), "%v", err)
}

func TestMentionsTakenBack(t *testing.T) {
	f := newInboxFixture(t)
	store := db.NewNotificationsStore(f.db)
	mention := func(u *db.User) string { return fmt.Sprintf("<@%d>", u.ID) }
	edit := func(comment *Comment, body string) {
		t.Helper()
		_, err := f.hub.UpdateComment(f.ctx, f.project, f.tasks, f.record("t1"), Origin{UserID: f.ann.ID}, comment.ID, body)
		require.NoError(t, err)
	}
	remove := func(comment *Comment) {
		t.Helper()
		require.NoError(t, f.hub.DeleteComment(f.ctx, f.project, f.tasks, f.record("t1"), Origin{UserID: f.ann.ID}, comment.ID))
	}

	wrong := f.comment(f.ann, mention(f.ben)+" look")
	require.NoError(t, f.db.Model(&db.Notification{}).Where("user_id = ?", f.ben.ID).Update("email_at", time.Now()).Error)
	remove(wrong)
	count, err := store.CountRecords(f.ctx, f.ben.ID)
	require.NoError(t, err)
	assert.Zero(t, count)
	due, err := store.ClaimDue(f.ctx, time.Now().Add(time.Hour), time.Now().Add(2*time.Hour))
	require.NoError(t, err)
	assert.Empty(t, due, "nor is it emailed")

	both := f.comment(f.ann, mention(f.ben)+" "+mention(f.owner)+" look")
	edit(both, mention(f.owner)+" look")
	assert.Empty(t, f.inbox(f.ben))
	assert.Equal(t, []string{"t1 mentioned"}, f.inbox(f.owner), "still mentioned")

	// Another comment goes on mentioning ben.
	first := f.comment(f.ann, mention(f.ben)+" first")
	f.comment(f.ann, mention(f.ben)+" second")
	edit(first, "first")
	remove(first)
	assert.Equal(t, []string{"t1 mentioned"}, f.inbox(f.ben))

	// A question is withdrawn along with its mentions.
	question := f.ask("Which plan, "+mention(f.owner)+"?", planInput())
	_, err = store.Close(f.ctx, db.CloseNotificationsOptions{UserID: f.owner.ID, Informational: true})
	require.NoError(t, err)
	remove(question)
	assert.Empty(t, f.inbox(f.owner))
}

// The transaction fails if the people to tell can not be read, instead of telling nobody.
func TestNotifyFailure(t *testing.T) {
	f := newInboxFixture(t)
	record := f.record("t1")
	record.Data = []byte(`{"` + roleField(db.FieldRoleStage) + `":"optReview"}`)
	events := newWriteEvents(f.project, f.tasks, Origin{UserID: f.bot.ID})
	events.records(f.tasks, events.origin, []RecordEvent{{Kind: RecordUpdated, Record: record, Fields: []string{roleField(db.FieldRoleStage)}}})
	_, err := events.fieldsOf(f.ctx, f.db, f.tasks)
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(f.ctx)
	cancel()
	assert.ErrorIs(t, f.hub.notify(ctx, f.db, events), context.Canceled)
}
