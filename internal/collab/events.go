package collab

import (
	"context"
	"encoding/json"
	"sort"
	"sync"

	"github.com/cockroachdb/errors"
	"github.com/samber/lo"
	"gorm.io/datatypes"
	"gorm.io/gorm"

	"github.com/wuhan005/sayrud/internal/db"
	"github.com/wuhan005/sayrud/internal/routeutil"
)

// pendingEvent is an event of a write transaction before it is saved.
type pendingEvent struct {
	// typ identifies the project event to emit for this change.
	typ string
	// table is the table affected by the write.
	table *db.SLTable
	// origin identifies the actor responsible for the change.
	origin Origin
	// record is the record change of a record event.
	record *RecordEvent
	// recordUID is the record of a comment event.
	recordUID string
	// comment is the comment after the change.
	comment *db.SLRecordComment
	// previous holds the mentions from before the comment was edited.
	previous []db.CommentMention
	// asker is the bot asking the question which the comment answers, or which is closed by another writer.
	asker int64
	// action is what is asked of the agents of the task.
	action *db.ProjectEventAction
	// agents are the bots in the agent field of the record, which are only read by flush unless something is asked of them.
	agents []int64
}

// txEvents collects the events of a write transaction in order. They are saved by flush, which must be the last statement of the
// transaction: it takes the next sequence numbers of the project and keeps the counter row locked until the transaction ends.
type txEvents struct {
	// projectID selects the project stream that assigns sequence numbers.
	projectID int64
	// pending holds changes in the order they occurred in the transaction.
	pending []*pendingEvent
	// flushed reports whether any events are saved, the waiters are woken after committing.
	flushed bool

	// project owns the tables affected by the transaction.
	project *db.Project
	// origin identifies the writer to credit for changes to related tables.
	origin Origin
	// newFields are the fields added by the transaction, whose values are not restricted to their writers yet.
	newFields map[string]bool
	// checked counts pending events already checked for writer permissions.
	checked int
	// synced counts pending events whose changes have propagated through relations.
	synced int
	// related are the tables changed through the relations keyed by ID, besides the ones written.
	related map[int64]*batchTable
	// changesets are the changes appended to related tables.
	changesets []*Changeset
	// queued reports whether changes to related tables enqueued workflow runs.
	queued bool

	// fields maps each table ID to its field definitions after the writes.
	fields map[int64]db.SLFieldList
	// directory caches the project members used to resolve the events.
	directory *routeutil.Directory
	// requests are the changed requests of the records.
	requests []requestChange
	// told maps each user whose inbox changed to any new notifications.
	told map[int64][]*inboxNotice
	// toldOrder lists user IDs in the order their inboxes first changed.
	toldOrder []int64
}

// fieldsOf returns the fields of the table after the writes.
func (e *txEvents) fieldsOf(ctx context.Context, tx *gorm.DB, table *db.SLTable) (db.SLFieldList, error) {
	if fields, ok := e.fields[table.ID]; ok {
		return fields, nil
	}
	fields, err := db.NewSLFieldsStore(tx).ListByTableID(ctx, table.ID)
	if err != nil {
		return nil, errors.Wrap(err, "list fields")
	}
	if e.fields == nil {
		e.fields = map[int64]db.SLFieldList{}
	}
	e.fields[table.ID] = fields
	return fields, nil
}

// directoryOf returns the members of the project.
func (e *txEvents) directoryOf(ctx context.Context, tx *gorm.DB) (*routeutil.Directory, error) {
	if e.directory == nil {
		directory, err := routeutil.LoadDirectory(ctx, tx, e.projectID)
		if err != nil {
			return nil, errors.Wrap(err, "load directory")
		}
		e.directory = directory
	}
	return e.directory, nil
}

// tell records that the notifications of the user have changed, with the new ones if any.
func (e *txEvents) tell(userID int64, notices ...*inboxNotice) {
	if e.told == nil {
		e.told = map[int64][]*inboxNotice{}
	}
	if _, ok := e.told[userID]; !ok {
		e.toldOrder = append(e.toldOrder, userID)
	}
	e.told[userID] = append(e.told[userID], notices...)
}

// newWriteEvents returns the events of a transaction writing the table by origin.
func newWriteEvents(project *db.Project, table *db.SLTable, origin Origin) *txEvents {
	return &txEvents{projectID: table.ProjectID, project: project, origin: origin}
}

// addNewField records a field added by the transaction.
func (e *txEvents) addNewField(uid string) {
	if e.newFields == nil {
		e.newFields = map[string]bool{}
	}
	e.newFields[uid] = true
}

// relatedTable returns the changes of the table made through the relations.
func (e *txEvents) relatedTable(table *db.SLTable) *batchTable {
	if e.related == nil {
		e.related = map[int64]*batchTable{}
	}
	if e.related[table.ID] == nil {
		e.related[table.ID] = &batchTable{table: table}
	}
	return e.related[table.ID]
}

// records adds the record changes, the updates without changed fields are dropped.
func (e *txEvents) records(table *db.SLTable, origin Origin, events []RecordEvent) {
	for i := range events {
		ev := events[i]
		var typ string
		switch ev.Kind {
		case RecordCreated:
			typ = db.EventRecordCreated
		case RecordUpdated:
			if len(ev.Fields) == 0 {
				continue
			}
			typ = db.EventRecordUpdated
		case RecordDeleted:
			typ = db.EventRecordDeleted
		default:
			continue
		}
		e.pending = append(e.pending, &pendingEvent{typ: typ, table: table, origin: origin, record: &ev})
	}
}

// comment adds the comment change, previous are the mentions before an update.
func (e *txEvents) comment(typ string, table *db.SLTable, recordUID string, origin Origin, comment *db.SLRecordComment, previous []db.CommentMention) {
	e.pending = append(e.pending, &pendingEvent{typ: typ, table: table, origin: origin, recordUID: recordUID, comment: comment, previous: previous})
}

// attentionResolved adds the end of the question. The bot asking it is addressed by the answer, which is the previous event, or by the question closed by another.
func (e *txEvents) attentionResolved(table *db.SLTable, recordUID string, origin Origin, question *db.SLRecordComment) {
	event := &pendingEvent{typ: db.EventAttentionResolved, table: table, origin: origin, recordUID: recordUID, comment: question}
	if n := len(e.pending); question.Content().Attention.Status == db.AttentionAnswered && n > 0 && e.pending[n-1].comment != nil && e.pending[n-1].comment.RootID == question.ID {
		e.pending[n-1].asker = question.AuthorID
	} else {
		event.asker = question.AuthorID
	}
	e.pending = append(e.pending, event)
}

// action adds the request about the field of the record.
func (e *txEvents) action(table *db.SLTable, recordUID string, origin Origin, field *db.SLField, request *db.RecordRequest, agents []int64) {
	e.pending = append(e.pending, &pendingEvent{typ: db.EventRecordAction, table: table, origin: origin, recordUID: recordUID, agents: agents, action: &db.ProjectEventAction{
		FieldUID: field.UID, FieldLabel: field.Label, ActionUID: request.ActionUID, Name: request.Name, Value: request.Value,
	}})
}

// tableDeleted adds the deletion of the table.
func (e *txEvents) tableDeleted(table *db.SLTable, origin Origin) {
	e.pending = append(e.pending, &pendingEvent{typ: db.EventTableDeleted, table: table, origin: origin})
}

// flush builds and saves the events, it does nothing if there are none.
func (e *txEvents) flush(ctx context.Context, tx *gorm.DB) error {
	if e == nil || len(e.pending) == 0 {
		return nil
	}
	userIDs := []int64{}
	if err := e.loadAgents(ctx, tx); err != nil {
		return err
	}
	for _, p := range e.pending {
		userIDs = append(userIDs, p.agents...)
		if p.origin.WorkflowID == 0 && p.origin.UserID != 0 {
			userIDs = append(userIDs, p.origin.UserID)
		}
		if p.record == nil {
			continue
		}
		list, err := e.fieldsOf(ctx, tx, p.table)
		if err != nil {
			return err
		}
		for _, f := range list {
			if f.Type == db.MemberFieldType {
				userIDs = append(userIDs, memberIDsOf(p.record.Record.Data, f.UID)...)
			}
		}
	}
	bots := map[int64]bool{}
	if userIDs = lo.Uniq(userIDs); len(userIDs) > 0 {
		users, err := db.NewUsersStore(tx).ListByIDs(ctx, userIDs)
		if err != nil {
			return errors.Wrap(err, "list users")
		}
		for _, u := range users {
			bots[u.ID] = u.IsBot()
		}
	}

	events := make([]*db.ProjectEvent, 0, len(e.pending))
	for _, p := range e.pending {
		event := &db.ProjectEvent{
			Type:     p.typ,
			TableID:  p.table.ID,
			TableUID: p.table.UID,
		}
		switch {
		case p.origin.WorkflowID != 0:
			event.ActorKind, event.ActorWorkflowID = db.EventActorWorkflow, p.origin.WorkflowID
		case p.origin.UserID != 0:
			event.ActorKind, event.ActorUserID = db.EventActorHuman, p.origin.UserID
			if bots[p.origin.UserID] {
				event.ActorKind = db.EventActorBot
			}
		default:
			event.ActorKind = db.EventActorSystem
		}
		var data db.ProjectEventData
		var addressed []int64
		switch {
		case p.record != nil:
			event.RecordUID = p.record.Record.UID
			data.Changes, addressed = recordEventChanges(p.record, e.fields[p.table.ID], bots)
		case p.comment != nil:
			event.RecordUID, event.CommentID = p.recordUID, p.comment.ID
			data.RootID, data.ReplyToID, data.Kind = p.comment.RootID, p.comment.ReplyToID, string(p.comment.Kind)
			if attention := p.comment.Content().Attention; attention != nil && p.typ == db.EventAttentionResolved {
				data.Attention = &db.ProjectEventAttention{Status: attention.Status, AnswerID: attention.AnswerID}
			}
			if p.asker != 0 {
				addressed = append(addressed, p.asker)
			}
			if p.typ == db.EventCommentCreated || p.typ == db.EventCommentUpdated {
				for _, m := range p.comment.Mentions {
					if m.IsBot && !lo.ContainsBy(p.previous, func(old db.CommentMention) bool { return old.UserID == m.UserID }) {
						addressed = append(addressed, m.UserID)
					}
				}
			}
		case p.action != nil:
			event.RecordUID, data.Action, addressed = p.recordUID, p.action, p.agents
		default:
			data.TableName = p.table.Name
		}
		data.Agents = lo.Filter(lo.Uniq(p.agents), func(id int64, _ int) bool { return bots[id] })
		// The writer never addresses itself.
		addressed = lo.Without(lo.Uniq(addressed), event.ActorUserID)
		event.Addressed = datatypes.JSONSlice[int64](addressed)
		raw, err := json.Marshal(data)
		if err != nil {
			return errors.Wrap(err, "encode event")
		}
		event.Data = raw
		events = append(events, event)
	}
	if _, err := db.NewProjectEventsStore(tx).Append(ctx, e.projectID, events); err != nil {
		return errors.Wrap(err, "append events")
	}
	e.flushed = true
	return nil
}

// loadAgents reads who works on the tasks of the events. An update also counts who did before it, so that a bot learns that its task is given to another.
func (e *txEvents) loadAgents(ctx context.Context, tx *gorm.DB) error {
	commented := map[int64]*db.SLRecord{}
	for _, p := range e.pending {
		if p.record == nil && p.comment == nil {
			continue
		}
		fields, err := e.fieldsOf(ctx, tx, p.table)
		if err != nil {
			return err
		}
		field := fields.ByRole(db.FieldRoleAgent)
		if field == nil {
			continue
		}
		if p.record != nil {
			p.agents = append(memberIDsOf(p.record.Record.Data, field.UID), memberIDsOf(p.record.Previous, field.UID)...)
			continue
		}
		record, ok := commented[p.comment.SLRecordID]
		if !ok {
			if record, err = db.NewSLRecordsStore(tx).GetByID(ctx, p.comment.SLRecordID); err != nil {
				return errors.Wrap(err, "get record")
			}
			commented[record.ID] = record
		}
		p.agents = memberIDsOf(record.Data, field.UID)
	}
	return nil
}

// recordEventChanges returns the changed fields of the record event in the order of the fields, and the bots newly put in its member fields.
func recordEventChanges(ev *RecordEvent, fields db.SLFieldList, bots map[int64]bool) ([]*db.ProjectEventChange, []int64) {
	if ev.Kind == RecordDeleted {
		return nil, nil
	}
	current, previous := map[string]json.RawMessage{}, map[string]json.RawMessage{}
	_ = json.Unmarshal(ev.Record.Data, &current)
	if ev.Kind == RecordUpdated {
		_ = json.Unmarshal(ev.Previous, &previous)
	}
	keys := ev.Fields
	if ev.Kind == RecordCreated {
		keys = lo.Keys(current)
	}
	byUID := lo.KeyBy(fields, func(f *db.SLField) string { return f.UID })
	position := map[string]int{}
	for i, f := range fields {
		position[f.UID] = i
	}
	keys = lo.Uniq(keys)
	sort.Slice(keys, func(i, j int) bool {
		pi, iok := position[keys[i]]
		pj, jok := position[keys[j]]
		if iok != jok {
			return iok
		}
		if pi != pj {
			return pi < pj
		}
		return keys[i] < keys[j]
	})

	changes := make([]*db.ProjectEventChange, 0, len(keys))
	var addressed []int64
	for _, uid := range keys {
		change := &db.ProjectEventChange{FieldUID: uid, FieldLabel: uid}
		field := byUID[uid]
		if field != nil {
			change.FieldLabel, change.FieldType = field.Label, field.Type
		}
		if v := previous[uid]; len(v) > 0 && string(v) != "null" {
			change.OldValue = datatypes.JSON(v)
		}
		if v := current[uid]; len(v) > 0 && string(v) != "null" {
			change.NewValue = datatypes.JSON(v)
		}
		if change.OldValue == nil && change.NewValue == nil {
			continue
		}
		if field != nil && field.Type == db.MemberFieldType {
			before := memberIDsOf(ev.Previous, uid)
			for _, id := range memberIDsOf(ev.Record.Data, uid) {
				if bots[id] && !lo.Contains(before, id) {
					addressed = append(addressed, id)
				}
			}
		}
		changes = append(changes, change)
	}
	return changes, addressed
}

// memberIDsOf returns the users in the member value of the field in the record data.
func memberIDsOf(data []byte, fieldUID string) []int64 {
	if len(data) == 0 {
		return nil
	}
	values := map[string]interface{}{}
	if err := json.Unmarshal(data, &values); err != nil {
		return nil
	}
	return routeutil.MemberIDs(values[fieldUID])
}

// eventWaiters wakes the requests waiting for new events of a project.
type eventWaiters struct {
	// mu protects the map of project notification channels.
	mu sync.Mutex
	// chans are closed when the project of the key has new events.
	chans map[int64]chan struct{}
}

func (w *eventWaiters) wait(projectID int64) <-chan struct{} {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.chans == nil {
		w.chans = map[int64]chan struct{}{}
	}
	ch, ok := w.chans[projectID]
	if !ok {
		ch = make(chan struct{})
		w.chans[projectID] = ch
	}
	return ch
}

func (w *eventWaiters) notify(projectID int64) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if ch, ok := w.chans[projectID]; ok {
		close(ch)
		delete(w.chans, projectID)
	}
}

func (w *eventWaiters) notifyAll() {
	w.mu.Lock()
	defer w.mu.Unlock()
	for id, ch := range w.chans {
		close(ch)
		delete(w.chans, id)
	}
}

// WaitEvents returns a channel closed once the project has new events.
// Register before reading the stream so that an event committed in between is not missed; wake-ups are hints and may be lost.
func (h *Hub) WaitEvents(projectID int64) <-chan struct{} {
	return h.eventWaiters.wait(projectID)
}

// eventsCommitted wakes the waiters of this instance and the other instances after a transaction saving events commits.
func (h *Hub) eventsCommitted(e *txEvents) {
	if e == nil || !e.flushed {
		return
	}
	h.broadcastEvent(clusterEvent{Kind: clusterEventEvents, ProjectID: e.projectID})
}

// Draining returns a channel closed once the hub begins draining, the long polls return early.
func (h *Hub) Draining() <-chan struct{} {
	return h.drained
}

// maxTransactionAttempts limits the restarts of a transaction whose tables are being related to other tables.
const maxTransactionAttempts = 5

// transaction runs fn in a write transaction, checks the writers of the record changes it collects, lets the relations follow them, clears the requests they
// answer, resumes the workflow runs waiting for them, opens and closes the notifications of the people, and saves the events as the last statement before committing. It is restarted if lockTables, the first statement of fn, finds the relations of the tables changed.
func (h *Hub) transaction(ctx context.Context, events *txEvents, fn func(tx *gorm.DB) error) error {
	var err error
	for range maxTransactionAttempts {
		err = h.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if err := fn(tx); err != nil {
				return err
			}
			if err := h.settle(ctx, tx, events); err != nil {
				return err
			}
			if err := h.saveRelated(ctx, tx, events); err != nil {
				return err
			}
			if err := h.answerRequests(ctx, tx, events); err != nil {
				return errors.Wrap(err, "answer requests")
			}
			if err := h.resolveRuns(ctx, tx, events); err != nil {
				return err
			}
			if err := h.notify(ctx, tx, events); err != nil {
				return err
			}
			return events.flush(ctx, tx)
		})
		if !errors.Is(err, errRelationsChanged) {
			break
		}
	}
	if err != nil {
		return err
	}
	h.eventsCommitted(events)
	h.notifyRelated(ctx, events)
	h.notifyRequests(events)
	h.notifyPeople(events)
	return nil
}

// settle checks the record changes collected since the last call, and lets the relations follow them.
func (h *Hub) settle(ctx context.Context, tx *gorm.DB, events *txEvents) error {
	if err := h.checkWriters(ctx, tx, events); err != nil {
		return err
	}
	return errors.Wrap(h.syncRelations(ctx, tx, events), "sync relations")
}

// DeleteTable deletes the table with a table.deleted event by origin; the records are not announced one by one. The relation fields of the other tables
// linking to it become texts with the titles of the linked records.
func (h *Hub) DeleteTable(ctx context.Context, project *db.Project, table *db.SLTable, origin Origin) error {
	events := newWriteEvents(project, table, origin)
	return h.transaction(ctx, events, func(tx *gorm.DB) error {
		// Lock the table so that the events of the writes in progress come first.
		if err := lockTables(ctx, tx, table.ProjectID, table.ID); err != nil {
			return err
		}
		if err := h.releaseRelations(ctx, tx, table, events); err != nil {
			return errors.Wrap(err, "release relations")
		}
		if err := db.NewSLTablesStore(tx).DeleteByID(ctx, table.ID); err != nil {
			return err
		}
		events.tableDeleted(table, origin)
		return nil
	})
}
