package api

import (
	"cmp"
	stdcontext "context"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/samber/lo"
	"github.com/sirupsen/logrus"
	"gorm.io/gorm"

	"github.com/wuhan005/sayrud/internal/context"
	"github.com/wuhan005/sayrud/internal/db"
	"github.com/wuhan005/sayrud/internal/dbutil"
	"github.com/wuhan005/sayrud/internal/dto"
	"github.com/wuhan005/sayrud/internal/routeutil"
)

const (
	defaultMetricsWeeks = 8
	maxMetricsWeeks     = 26
	// maxCostlyTasks is the number of the tasks which have waited the longest for people.
	maxCostlyTasks = 10
)

// GetTaskMetrics
// @Summary Get the metrics of the agent tasks
// @Tags Projects
// @Description How much attention the agent tasks of the project have taken from the people, by the week in which they ended. The averages and the shares are
// @Description of all the tasks which have ended, also the ones which were stopped.
// @Produce json
// @Param projectUID path string true "Project UID"
// @Param weeks query int false "Number of the weeks up to the current one, 1 to 26, 8 by default"
// @Param table query string false "UID of a table of agent tasks, all of them if absent"
// @Param timezone query string false "Time zone of the weeks, which start on Monday, e.g. Asia/Shanghai; UTC by default"
// @Success 200 {object} dto.ProjectTaskMetrics
// @Failure 400 {string} string "Invalid weeks or time zone, or the table is not of this project"
// @Failure 403 {string} string "Permission denied"
// @Failure 404 {string} string "Project not found"
// @Failure 500 {string} string "Internal server error"
// @ID getTaskMetrics
// @Router /projects/{projectUID}/task-metrics [get]
func (projectRoute) TaskMetrics(ctx context.Context, tx dbutil.Transactor, project *db.Project) error {
	weeks := defaultMetricsWeeks
	if raw := ctx.Query("weeks"); raw != "" {
		var err error
		if weeks, err = strconv.Atoi(raw); err != nil || weeks < 1 || weeks > maxMetricsWeeks {
			return ctx.ApiError(http.StatusBadRequest, "project::invalid_weeks", maxMetricsWeeks)
		}
	}
	location, err := time.LoadLocation(ctx.Query("timezone"))
	if err != nil {
		return ctx.ApiError(http.StatusBadRequest, "project::invalid_timezone")
	}
	rctx := ctx.Request().Context()
	tables, err := taskTables(rctx, gormOf(tx), project)
	if err != nil {
		logrus.WithContext(rctx).WithError(err).Error("Failed to list task tables")
		return ctx.ApiServerError()
	}
	chosen := tables
	if uid := ctx.Query("table"); uid != "" {
		if chosen = lo.Filter(tables, func(t *taskTable, _ int) bool { return t.table.UID == uid }); len(chosen) == 0 {
			return ctx.ApiError(http.StatusBadRequest, "table::not_found")
		}
	}
	metrics, err := projectTaskMetrics(rctx, gormOf(tx), project, chosen, weeks, dbutil.Now().In(location))
	if err != nil {
		logrus.WithContext(rctx).WithError(err).Error("Failed to get task metrics")
		return ctx.ApiServerError()
	}
	metrics.Tables = lo.Map(tables, func(t *taskTable, _ int) dto.TaskTable { return dto.TaskTable{UID: t.table.UID, Name: t.table.Name} })
	return ctx.ApiSuccess(metrics)
}

// taskTable is a table of agent tasks.
type taskTable struct {
	table  *db.SLTable
	fields db.SLFieldList
	stage  *db.SLField
}

func taskTables(ctx stdcontext.Context, tx *gorm.DB, project *db.Project) ([]*taskTable, error) {
	list, err := db.NewSLTablesStore(tx).ListByFieldRole(ctx, project.ID, db.FieldRoleStage)
	if err != nil {
		return nil, errors.Wrap(err, "list tables")
	}
	tables := []*taskTable{}
	for _, table := range list {
		fields, err := db.NewSLFieldsStore(tx).ListByTableID(ctx, table.ID)
		if err != nil {
			return nil, errors.Wrap(err, "list fields")
		}
		if stage := fields.ByRole(db.FieldRoleStage); stage != nil {
			tables = append(tables, &taskTable{table: table, fields: fields, stage: stage})
		}
	}
	return tables, nil
}

// endedTask is a task which has ended, with its metrics.
type endedTask struct {
	// TaskHistory holds the task record and its stage changes.
	*db.TaskHistory
	// table provides the fields used to identify the agent and outcome.
	table *taskTable
	// endedAt records when the task last entered the ended stage.
	endedAt time.Time
	// metrics measures the time and attention spent on the task before it ended.
	metrics db.TaskMetrics
	// agents are the users in its agent field.
	agents []int64
	// agentID is the bot which has worked on it, 0 if there is none. It is set by projectTaskMetrics.
	agentID int64
	// completed reports whether the outcome was completed or merged, or the table has no outcome field.
	completed bool
}

func newEndedTask(table *taskTable, history *db.TaskHistory) *endedTask {
	t := &endedTask{TaskHistory: history, table: table}
	t.endedAt, _ = history.EndedAt()
	t.metrics = history.Metrics(t.endedAt)
	data := map[string]interface{}{}
	_ = json.Unmarshal(history.Record.Data, &data)
	if agent := table.fields.ByRole(db.FieldRoleAgent); agent != nil {
		t.agents = routeutil.MemberIDs(data[agent.UID])
	}
	// Without an outcome there is only one way to end.
	t.completed = true
	if outcome := table.fields.ByRole(db.FieldRoleOutcome); outcome != nil {
		t.completed = data[outcome.UID] == db.TaskOutcomeCompleted.Option() || data[outcome.UID] == db.TaskOutcomeMerged.Option()
	}
	return t
}

// monday returns the start of the week of the time in its location.
func monday(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day()-(int(t.Weekday())+6)%7, 0, 0, 0, 0, t.Location())
}

func projectTaskMetrics(ctx stdcontext.Context, tx *gorm.DB, project *db.Project, tables []*taskTable, weeks int, now time.Time) (*dto.ProjectTaskMetrics, error) {
	directory, err := routeutil.LoadDirectory(ctx, tx, project.ID)
	if err != nil {
		return nil, errors.Wrap(err, "load members")
	}
	// The weeks are days apart instead of hours, as the clocks may change in between.
	current := monday(now)
	start, before := current.AddDate(0, 0, -7*(weeks-1)), current.AddDate(0, 0, -7*(2*weeks-1))
	var tasks, previous []*endedTask
	for _, table := range tables {
		histories, err := db.NewSLRecordChangesStore(tx).ListEndedTasks(ctx, table.table.ID, table.stage.UID, before)
		if err != nil {
			return nil, errors.Wrap(err, "list ended tasks")
		}
		ended := lo.Map(histories, func(h *db.TaskHistory, _ int) *endedTask { return newEndedTask(table, h) })
		// The bots who have left are not in the directory yet.
		if err := directory.Preload(lo.FlatMap(ended, func(t *endedTask, _ int) []int64 { return t.agents }), nil); err != nil {
			return nil, errors.Wrap(err, "load agents")
		}
		for _, task := range ended {
			task.agentID, _ = lo.Find(task.agents, func(id int64) bool { user := directory.User(id); return user != nil && user.IsBot() })
			if task.endedAt.Before(start) {
				previous = append(previous, task)
			} else {
				tasks = append(tasks, task)
			}
		}
	}

	out := &dto.ProjectTaskMetrics{Total: summarize(tasks), Previous: summarize(previous), Weeks: []dto.TaskMetricsWeek{}, Agents: []dto.TaskMetricsAgent{}, Tasks: []dto.CostlyTask{}}
	byWeek := lo.GroupBy(tasks, func(t *endedTask) string { return monday(t.endedAt.In(now.Location())).Format(time.DateOnly) })
	for i := 0; i < weeks; i++ {
		day := current.AddDate(0, 0, -7*i).Format(time.DateOnly)
		out.Weeks = append(out.Weeks, dto.TaskMetricsWeek{Start: day, TaskMetricsSummary: summarize(byWeek[day])})
	}
	byAgent := lo.GroupBy(tasks, func(t *endedTask) int64 { return t.agentID })
	for id, group := range byAgent {
		out.Agents = append(out.Agents, dto.TaskMetricsAgent{UserID: id, TaskMetricsSummary: summarize(group)})
	}
	slices.SortFunc(out.Agents, func(a, b dto.TaskMetricsAgent) int {
		return cmp.Or(cmp.Compare(b.Ended, a.Ended), cmp.Compare(a.UserID, b.UserID))
	})

	costly := lo.Filter(tasks, func(t *endedTask, _ int) bool { return t.metrics.Waiting > 0 })
	slices.SortStableFunc(costly, func(a, b *endedTask) int { return cmp.Compare(b.metrics.Waiting, a.metrics.Waiting) })
	for _, t := range costly[:min(len(costly), maxCostlyTasks)] {
		out.Tasks = append(out.Tasks, dto.CostlyTask{
			TableUID: t.table.table.UID, RecordUID: t.Record.UID, Title: directory.RecordTitle(t.table.fields, t.Record), EndedAt: t.endedAt, TaskMetrics: dto.ToTaskMetrics(t.metrics),
		})
	}
	return out, nil
}

// summarize returns the totals and the averages of the tasks, which are 0 without any.
func summarize(tasks []*endedTask) dto.TaskMetricsSummary {
	var s dto.TaskMetricsSummary
	var duration, waiting time.Duration
	for _, t := range tasks {
		s.Ended++
		if t.completed {
			s.Completed++
		}
		if t.metrics.Interventions > 0 {
			s.WithPeople++
		}
		s.SentBack += t.metrics.SentBack
		duration += t.metrics.Duration
		waiting += t.metrics.Waiting
	}
	if s.Ended > 0 {
		s.DurationSeconds, s.WaitingSeconds = int64(duration.Seconds())/int64(s.Ended), int64(waiting.Seconds())/int64(s.Ended)
	}
	return s
}

// GetRecordTaskMetrics
// @Summary Get the metrics of an agent task
// @Tags Records
// @Description How long the task has taken and has waited for people, up to now if it has not ended, and how often it needed them.
// @Produce json
// @Param projectUID path string true "Project UID"
// @Param tableUID path string true "Table UID"
// @Param recordUID path string true "Record UID"
// @Success 200 {object} dto.TaskMetrics
// @Failure 400 {string} string "The table has no agent tasks"
// @Failure 403 {string} string "Permission denied"
// @Failure 404 {string} string "Project, table or record not found"
// @Failure 500 {string} string "Internal server error"
// @ID getRecordTaskMetrics
// @Router /projects/{projectUID}/tables/{tableUID}/records/{recordUID}/task-metrics [get]
func (schemalessRoute) TaskMetrics(ctx context.Context, table *db.SLTable, record *db.SLRecord) error {
	rctx := ctx.Request().Context()
	fields, err := db.SLFields.ListByTableID(rctx, table.ID)
	if err != nil {
		logrus.WithContext(rctx).WithError(err).Error("Failed to list fields")
		return ctx.ApiServerError()
	}
	stage := fields.ByRole(db.FieldRoleStage)
	if stage == nil {
		return ctx.ApiError(http.StatusBadRequest, "record::not_a_task")
	}
	history, err := db.SLRecordChanges.GetTask(rctx, record, stage.UID)
	if err != nil {
		logrus.WithContext(rctx).WithError(err).Error("Failed to get the history of a task")
		return ctx.ApiServerError()
	}
	return ctx.ApiSuccess(dto.ToTaskMetrics(history.Metrics(dbutil.Now())))
}
