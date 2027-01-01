package db

import (
	"context"
	"testing"
	"time"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// newNotificationsDB has the project 1 of the user 1 with the member 2, and the table 1 with the records 1 to 3.
func newNotificationsDB(t *testing.T) *gorm.DB {
	tx := newTestDB(t, &Notification{}, &Project{}, &ProjectMember{}, &SLTable{}, &SLRecord{})
	project := &Project{UID: "prj1", Name: "Tasks", OwnerUserID: 1}
	require.NoError(t, tx.Create(project).Error)
	require.NoError(t, tx.Create(&ProjectMember{ProjectID: project.ID, UserID: 2, Role: ProjectRoleViewer}).Error)
	table := &SLTable{UID: "tbl1", ProjectID: project.ID, Name: "Tasks"}
	require.NoError(t, tx.Create(table).Error)
	for _, uid := range []string{"rec1", "rec2", "rec3"} {
		require.NoError(t, tx.Create(&SLRecord{UID: uid, SLTableID: table.ID, Data: []byte("{}")}).Error)
	}
	return tx
}

func newNotification(userID, recordID int64, typ NotificationType, at time.Time) *Notification {
	return &Notification{UserID: userID, SLRecordID: recordID, Type: typ, SLTableID: 1, ProjectID: 1, CreatedAt: at}
}

func TestNotificationsStore(t *testing.T) {
	ctx := context.Background()
	tx := newNotificationsDB(t)
	store := NewNotificationsStore(tx)
	now := time.Now().Truncate(time.Millisecond)
	at := func(minutes int) time.Time { return now.Add(time.Duration(minutes) * time.Minute) }
	require.NoError(t, store.Notify(ctx, nil))
	require.NoError(t, store.Notify(ctx, []*Notification{
		newNotification(2, 1, NotificationAsked, at(-5)),
		newNotification(2, 1, NotificationMentioned, at(-4)),
		newNotification(2, 2, NotificationEnded, at(-3)),
		newNotification(2, 3, NotificationMentioned, at(-1)),
		newNotification(1, 1, NotificationMentioned, at(-2)),
	}))
	list := func(userID int64, filter NotificationFilter, limit, offset int) []string {
		t.Helper()
		records, total, err := store.ListRecords(ctx, ListNotifiedRecordsOptions{UserID: userID, Filter: filter, Limit: limit, Offset: offset})
		require.NoError(t, err)
		if offset == 0 && limit > 3 {
			assert.Equal(t, int64(len(records)), total)
		}
		return lo.Map(records, func(r *NotifiedRecord, _ int) string {
			assert.Equal(t, "tbl1", r.TableUID)
			return r.RecordUID
		})
	}
	unread := func(userID int64) []string {
		t.Helper()
		records, err := store.ListUnread(ctx, userID, 10)
		require.NoError(t, err)
		return lo.Map(records, func(r *NotifiedRecord, _ int) string { return r.RecordUID })
	}
	assert.Equal(t, []string{"rec1", "rec3", "rec2"}, list(2, NotificationFilterUnread, 10, 0), "the ones needing an action come first")
	assert.Equal(t, []string{"rec3"}, list(2, NotificationFilterUnread, 1, 1))
	assert.Equal(t, []string{"rec1"}, list(1, NotificationFilterUnread, 10, 0), "the owner is not in the members")
	assert.Empty(t, list(3, NotificationFilterUnread, 10, 0))
	assert.Equal(t, []string{"rec3", "rec2", "rec1"}, unread(2))
	types := func(filter NotificationFilter) []NotificationType {
		t.Helper()
		notifications, err := store.ListByRecords(ctx, 2, []int64{1, 2}, filter)
		require.NoError(t, err)
		return lo.Map(notifications, func(n *Notification, _ int) NotificationType { return n.Type })
	}
	assert.Equal(t, []NotificationType{NotificationEnded, NotificationMentioned, NotificationAsked}, types(NotificationFilterUnread))
	assert.Equal(t, []string{"rec3", "rec2", "rec1"}, list(2, NotificationFilterAll, 10, 0), "the latest come first")
	assert.Equal(t, []string{"rec3", "rec1"}, list(2, NotificationFilterMentioned, 10, 0))

	// Reading a record leaves what needs an action.
	users, err := store.Close(ctx, CloseNotificationsOptions{UserID: 2, SLRecordID: 1, Informational: true})
	require.NoError(t, err)
	assert.Equal(t, []int64{2}, users)
	assert.Equal(t, []string{"rec3", "rec2"}, unread(2))
	assert.Equal(t, []string{"rec1", "rec3", "rec2"}, list(2, NotificationFilterUnread, 10, 0))
	assert.Equal(t, []NotificationType{NotificationEnded, NotificationAsked}, types(NotificationFilterUnread))
	assert.Equal(t, []NotificationType{NotificationEnded, NotificationMentioned, NotificationAsked}, types(NotificationFilterAll))
	assert.Equal(t, []NotificationType{NotificationMentioned, NotificationAsked}, types(NotificationFilterMentioned))
	users, err = store.Close(ctx, CloseNotificationsOptions{UserID: 2, SLRecordID: 1, Informational: true})
	require.NoError(t, err)
	assert.Empty(t, users, "nothing changed")
	users, err = store.Close(ctx, CloseNotificationsOptions{SLRecordID: 1, Types: []NotificationType{NotificationMentioned, NotificationAsked}})
	require.NoError(t, err)
	assert.ElementsMatch(t, []int64{1, 2}, users)
	assert.Equal(t, []string{"rec3", "rec2"}, list(2, NotificationFilterUnread, 10, 0))
	require.NoError(t, tx.Model(&Notification{}).Where("sl_record_id = ?", 3).Update("comment_id", 9).Error)
	users, err = store.Close(ctx, CloseNotificationsOptions{CommentID: 9, Types: []NotificationType{NotificationAsked}})
	require.NoError(t, err)
	assert.Empty(t, users)
	assert.Equal(t, []string{"rec3", "rec2", "rec1"}, list(2, NotificationFilterAll, 10, 0), "what is done stays in its place")
	assert.Equal(t, []string{"rec3", "rec1"}, list(2, NotificationFilterMentioned, 10, 0))

	// The records which are gone or no longer accessible are left out.
	require.NoError(t, tx.Delete(&SLRecord{}, "uid = ?", "rec2").Error)
	assert.Equal(t, []string{"rec3"}, list(2, NotificationFilterUnread, 10, 0))
	assert.Equal(t, []string{"rec3"}, unread(2))
	require.NoError(t, tx.Delete(&ProjectMember{}, "user_id = ?", 2).Error)
	assert.Empty(t, list(2, NotificationFilterUnread, 10, 0))
	assert.Empty(t, unread(2))
	require.NoError(t, store.Notify(ctx, []*Notification{newNotification(1, 1, NotificationMentioned, at(0))}))
	assert.Equal(t, []string{"rec1"}, list(1, NotificationFilterUnread, 10, 0), "opened again")
	require.NoError(t, tx.Delete(&SLTable{}, 1).Error)
	assert.Empty(t, list(1, NotificationFilterUnread, 10, 0))

	// A write of many records, e.g. an import, is saved in batches.
	many := lo.Times(6000, func(i int) *Notification { return newNotification(7, int64(100+i), NotificationWaiting, at(0)) })
	require.NoError(t, store.Notify(ctx, many))
	users, err = store.Close(ctx, CloseNotificationsOptions{UserID: 7})
	require.NoError(t, err)
	assert.Equal(t, []int64{7}, users)
	require.NoError(t, tx.Delete(&Notification{}, "user_id = ?", 7).Error)

	n, err := store.Prune(ctx, at(1), at(-3), 2)
	require.NoError(t, err)
	assert.Equal(t, int64(2), n)
	n, err = store.Prune(ctx, at(1), at(-2), 10)
	require.NoError(t, err)
	assert.Equal(t, int64(1), n)
	var left []*Notification
	require.NoError(t, tx.Order("sl_record_id").Find(&left).Error)
	assert.Equal(t, []int64{1, 3}, lo.Map(left, func(n *Notification, _ int) int64 { return n.SLRecordID }))
}

func TestNotificationEmails(t *testing.T) {
	ctx := context.Background()
	tx := newNotificationsDB(t)
	store := NewNotificationsStore(tx)
	now := time.Now().Truncate(time.Millisecond)
	due := func(n *Notification, minutes int) *Notification {
		n.EmailAt = lo.ToPtr(now.Add(time.Duration(minutes) * time.Minute))
		return n
	}
	emailAt := func(userID, recordID int64) *time.Time {
		t.Helper()
		list, err := store.ListByRecords(ctx, userID, []int64{recordID}, NotificationFilterUnread)
		require.NoError(t, err)
		require.Len(t, list, 1)
		return list[0].EmailAt
	}
	require.NoError(t, store.Notify(ctx, []*Notification{due(newNotification(2, 1, NotificationMentioned, now), 5)}))
	require.NoError(t, store.Notify(ctx, []*Notification{due(newNotification(2, 1, NotificationMentioned, now), 60)}))
	assert.Equal(t, now.Add(5*time.Minute).UnixMilli(), emailAt(2, 1).UnixMilli(), "still due at the first time")
	require.NoError(t, store.Notify(ctx, []*Notification{newNotification(2, 1, NotificationMentioned, now)}))
	assert.NotNil(t, emailAt(2, 1))
	_, err := store.Close(ctx, CloseNotificationsOptions{UserID: 2})
	require.NoError(t, err)
	require.NoError(t, store.Notify(ctx, []*Notification{due(newNotification(2, 1, NotificationMentioned, now), 60)}))
	assert.Equal(t, now.Add(time.Hour).UnixMilli(), emailAt(2, 1).UnixMilli(), "closing it forgets the time")

	// The user with any due gets all the open ones which have not been emailed.
	require.NoError(t, store.Notify(ctx, []*Notification{
		due(newNotification(2, 2, NotificationMentioned, now), -1),
		newNotification(2, 3, NotificationMentioned, now),
		due(newNotification(1, 1, NotificationMentioned, now), 1),
	}))
	lease := now.Add(10 * time.Minute)
	claimed, err := store.ClaimDue(ctx, now, lease)
	require.NoError(t, err)
	assert.ElementsMatch(t, []int64{1, 2}, lo.Map(claimed, func(n *Notification, _ int) int64 { return n.SLRecordID }))
	assert.Equal(t, int64(2), claimed[0].UserID)
	assert.Equal(t, NotificationMentioned, claimed[0].Type)
	again, err := store.ClaimDue(ctx, now, lease)
	require.NoError(t, err)
	assert.Empty(t, again, "leased")
	again, err = store.ClaimDue(ctx, lease, lease.Add(10*time.Minute))
	require.NoError(t, err)
	assert.Equal(t, int64(1), again[0].UserID)

	// Only the ones still leased are settled, a new reason during sending is not taken as emailed.
	ids := lo.Map(claimed, func(n *Notification, _ int) int64 { return n.ID })
	require.NoError(t, store.Notify(ctx, []*Notification{due(newNotification(2, 1, NotificationMentioned, now), 2)}))
	require.NoError(t, store.SettleEmail(ctx, ids, lease, nil))
	assert.Equal(t, now.Add(2*time.Minute).UnixMilli(), emailAt(2, 1).UnixMilli())
	assert.Nil(t, emailAt(2, 2))
	require.NoError(t, store.Notify(ctx, []*Notification{due(newNotification(2, 2, NotificationMentioned, now), 60)}))
	assert.Equal(t, now.Add(time.Hour).UnixMilli(), emailAt(2, 2).UnixMilli(), "emailed again for the new reason")
}
