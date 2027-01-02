package route

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wuhan005/sayrud/internal/db"
	"github.com/wuhan005/sayrud/internal/dto"
)

func TestTaskMetrics(t *testing.T) {
	ctx := context.Background()
	f := newMCPFixture(t)
	other, err := db.Users.CreateBot(ctx, "other", f.owner.ID)
	require.NoError(t, err)
	require.NoError(t, db.ProjectMembers.Set(ctx, f.project.ID, other.ID, db.ProjectRoleEditor))
	field := func(table *db.SLTable, label string, typ db.SLFieldType, role db.FieldRole) *db.SLField {
		created, err := db.SLFields.Create(ctx, db.CreateSLFieldOptions{SLTableID: table.ID, Label: label, Type: typ, Role: role, Position: 9, Metadata: map[string]interface{}{}})
		require.NoError(t, err)
		return created
	}
	stage, outcome, agent := field(f.table, "Stage", db.SingleSelectFieldType, db.FieldRoleStage), field(f.table, "Outcome", db.SingleSelectFieldType, db.FieldRoleOutcome), field(f.table, "Agent", db.MemberFieldType, db.FieldRoleAgent)
	second, err := db.SLTables.Create(ctx, f.project.ID, db.CreateSLTableOptions{Name: "Chores"})
	require.NoError(t, err)
	choreTitle, choreStage := field(second, "Title", db.TextFieldType, ""), field(second, "Stage", db.SingleSelectFieldType, db.FieldRoleStage)

	// The weeks start on Monday in Shanghai, where it is Monday while it is still Sunday in UTC.
	shanghai, err := time.LoadLocation("Asia/Shanghai")
	require.NoError(t, err)
	now := time.Now().In(shanghai)
	thisWeek := time.Date(now.Year(), now.Month(), now.Day()-(int(now.Weekday())+6)%7, 0, 0, 0, 0, shanghai)
	// task creates a task whose stages last for an hour each, and which ends with the last one.
	task := func(table *db.SLTable, stageUID, title string, data args, endedAt time.Time, stages ...string) *db.SLRecord {
		t.Helper()
		values := lo.Assign(args{lo.Ternary(table == second, choreTitle.UID, f.field.UID): title, stageUID: stages[len(stages)-1]}, data)
		raw, _ := json.Marshal(values)
		record, err := db.SLRecords.Create(ctx, table.ID, raw, db.SLRecordWriter{UserID: f.owner.ID})
		require.NoError(t, err)
		at := endedAt.Add(-time.Duration(len(stages)-1) * time.Hour)
		require.NoError(t, f.db.Model(record).UpdateColumn("created_at", at).Error)
		for i := 1; i < len(stages); i++ {
			require.NoError(t, f.db.Create(&db.SLRecordChange{SLTableID: table.ID, SLRecordID: record.ID, Kind: db.SLRecordChangeUpdated, FieldUID: stageUID,
				OldValue: []byte(`"` + stages[i-1] + `"`), NewValue: []byte(`"` + stages[i] + `"`), CreatedAt: at.Add(time.Duration(i) * time.Hour)}).Error)
		}
		return record
	}
	done, by := args{outcome.UID: "optCompleted"}, func(bot *db.User) args { return args{agent.UID: []int64{bot.ID}} }
	q, w, r, e := "optQueued", "optWorking", "optReview", "optEnded"
	task(f.table, stage.UID, "alone", lo.Assign(done, by(f.bot)), thisWeek, q, w, e)
	costly := task(f.table, stage.UID, "costly", lo.Assign(args{outcome.UID: "optMerged"}, by(f.bot)), thisWeek.Add(-time.Second), w, r, w, r, "optAnswer", e)
	task(f.table, stage.UID, "stopped", args{outcome.UID: "optStopped", agent.UID: []int64{f.owner.ID, other.ID}}, thisWeek.AddDate(0, 0, -7), w, "optBlocked", e)
	task(second, choreStage.UID, "chore", nil, thisWeek.AddDate(0, 0, -7), w, e)
	task(f.table, stage.UID, "before", lo.Assign(done, by(f.bot)), thisWeek.AddDate(0, 0, -7).Add(-time.Second), w, r, e)
	task(f.table, stage.UID, "long ago", done, thisWeek.AddDate(0, 0, -21).Add(-time.Second), w, e)
	task(f.table, stage.UID, "open", by(f.bot), now, w, r)
	task(f.table, stage.UID, "resumed", by(f.bot), now, w, e, w)
	task(f.table, stage.UID, "imported", done, now, e)
	deleted := task(f.table, stage.UID, "deleted", done, thisWeek, w, e)
	require.NoError(t, db.SLRecords.DeleteByID(ctx, deleted.ID, db.SLRecordWriter{}))

	get := func(query string) (int, *dto.ProjectTaskMetrics, string) {
		t.Helper()
		response := call(t, f.router, f.token, http.MethodGet, f.base+"/task-metrics?"+query, "")
		var out struct{ Data *dto.ProjectTaskMetrics }
		_ = json.Unmarshal(response.Body.Bytes(), &out)
		return response.Code, out.Data, response.Body.String()
	}
	code, metrics, body := get("weeks=2&timezone=Asia/Shanghai")
	require.Equal(t, http.StatusOK, code, body)
	hour := int64(3600)
	alone := dto.TaskMetricsSummary{Ended: 1, Completed: 1, DurationSeconds: 2 * hour}
	assert.Equal(t, []dto.TaskMetricsWeek{
		{Start: thisWeek.Format(time.DateOnly), TaskMetricsSummary: alone},
		{Start: thisWeek.AddDate(0, 0, -7).Format(time.DateOnly), TaskMetricsSummary: dto.TaskMetricsSummary{Ended: 3, Completed: 2, WithPeople: 2, WaitingSeconds: 4 * hour / 3, DurationSeconds: 8 * hour / 3, SentBack: 1}},
	}, metrics.Weeks)
	assert.Equal(t, dto.TaskMetricsSummary{Ended: 4, Completed: 3, WithPeople: 2, WaitingSeconds: hour, DurationSeconds: 10 * hour / 4, SentBack: 1}, metrics.Total, "stopped tasks have taken attention as well")
	assert.Equal(t, dto.TaskMetricsSummary{Ended: 1, Completed: 1, WithPeople: 1, WaitingSeconds: hour, DurationSeconds: 2 * hour}, metrics.Previous)
	assert.Equal(t, []int64{f.bot.ID, 0, other.ID}, lo.Map(metrics.Agents, func(a dto.TaskMetricsAgent, _ int) int64 { return a.UserID }))
	assert.Equal(t, 2, metrics.Agents[0].Ended)
	assert.Equal(t, []string{"costly", "stopped"}, lo.Map(metrics.Tasks, func(task dto.CostlyTask, _ int) string { return task.Title }))
	assert.Equal(t, dto.TaskMetrics{DurationSeconds: 5 * hour, WaitingSeconds: 3 * hour, Interventions: 2, SentBack: 1}, metrics.Tasks[0].TaskMetrics)
	assert.Equal(t, []dto.TaskTable{{UID: f.table.UID, Name: "Tasks"}, {UID: second.UID, Name: "Chores"}}, metrics.Tables)

	// The bots who have left are still the agents of their tasks. Those of as many tasks are in the order they were added.
	gone, err := db.Users.CreateBot(ctx, "gone", f.owner.ID)
	require.NoError(t, err)
	task(f.table, stage.UID, "of the one who left", lo.Assign(done, by(gone)), thisWeek.AddDate(0, 0, -7), w, "optBlocked", e)
	_, left, _ := get("weeks=2&timezone=Asia/Shanghai")
	assert.Equal(t, []int64{f.bot.ID, 0, other.ID, gone.ID}, lo.Map(left.Agents, func(a dto.TaskMetricsAgent, _ int) int64 { return a.UserID }))

	_, metrics, _ = get("weeks=2&timezone=Asia/Shanghai&table=" + second.UID)
	assert.Equal(t, 1, metrics.Total.Ended)
	assert.Equal(t, 1, metrics.Total.Completed, "without outcomes every end is a completion")
	assert.Len(t, metrics.Tables, 2)
	_, metrics, _ = get("")
	assert.Len(t, metrics.Weeks, 8)
	for _, query := range []string{"weeks=0", "weeks=27", "weeks=x", "timezone=Mars/Base", "table=tbl"} {
		code, _, _ := get(query)
		assert.Equal(t, http.StatusBadRequest, code, query)
	}

	// The metrics of one task, also of the open ones.
	response := call(t, f.router, f.token, http.MethodGet, f.base+"/tables/"+f.table.UID+"/records/"+costly.UID+"/task-metrics", "")
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	assert.JSONEq(t, fmt.Sprintf(`{"durationSeconds":%d,"waitingSeconds":%d,"interventions":2,"sentBack":1}`, 5*hour, 3*hour), string(dataOf(t, response.Body.Bytes())))
	plain, err := db.SLTables.Create(ctx, f.project.ID, db.CreateSLTableOptions{Name: "Notes"})
	require.NoError(t, err)
	note, err := db.SLRecords.Create(ctx, plain.ID, []byte(`{}`), db.SLRecordWriter{})
	require.NoError(t, err)
	assert.Equal(t, http.StatusBadRequest, call(t, f.router, f.token, http.MethodGet, f.base+"/tables/"+plain.UID+"/records/"+note.UID+"/task-metrics", "").Code)
	outsider := f.tokenOf(f.member("outsider", ""), allScopes)
	assert.Equal(t, http.StatusForbidden, call(t, f.router, outsider, http.MethodGet, f.base+"/task-metrics", "").Code)
}

func dataOf(t *testing.T, body []byte) json.RawMessage {
	t.Helper()
	var out struct{ Data json.RawMessage }
	require.NoError(t, json.Unmarshal(body, &out))
	return out.Data
}
