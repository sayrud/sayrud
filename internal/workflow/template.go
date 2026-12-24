package workflow

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/cockroachdb/errors"
	"github.com/samber/lo"
	"github.com/thanhpk/randstr"

	"github.com/wuhan005/sayrud/internal/db"
)

// Templates for new API workflows.
const (
	TemplateBlank  = "blank"
	TemplateCreate = "create"
	TemplateQuery  = "query"
)

// Templates for new date workflows on a table of agent tasks.
const (
	// TemplateTaskStalled reminds of the tasks the agent makes no progress on, and TemplateTaskWaiting of the ones waiting for a person.
	TemplateTaskStalled = "task_stalled"
	TemplateTaskWaiting = "task_waiting"
)

// ErrTemplateFields means the table does not have the fields of the template.
var ErrTemplateFields = errors.New("the table does not have the fields of the template")

// NewID returns a random identifier for a parameter or flow.
func NewID(prefix string) string {
	return prefix + strings.ToLower(randstr.String(8))
}

func varValue(path string) *Value {
	return &Value{Kind: ValueVar, Var: path}
}

// slug converts a name to a lowercase ASCII identifier, or returns an empty string if it can not be converted.
func slug(name string, sep rune) string {
	var b strings.Builder
	lastSep := true
	for _, r := range strings.ToLower(name) {
		switch {
		case r < unicode.MaxASCII && (unicode.IsLetter(r) || unicode.IsDigit(r)):
			b.WriteRune(r)
			lastSep = false
		case !lastSep:
			b.WriteRune(sep)
			lastSep = true
		}
	}
	return strings.Trim(b.String(), string(sep))
}

// BlankSpec returns the draft of a blank API workflow: a POST request that simply returns success.
func BlankSpec(path string) *Spec {
	return &Spec{
		Trigger: Trigger{Type: TriggerAPI, API: &APITrigger{
			Method: "POST", Path: path, Auth: Auth{Type: AuthNone}, Params: []Param{}, RateLimit: RateLimit{Limit: 60, Window: 60},
		}},
		Steps: []Step{{
			ID: "respond", Type: StepResponse, Config: &ResponseConfig{
				Status: 200,
				Body:   &Body{Type: BodyObject, Fields: []BodyField{{Key: "ok", Value: Body{Type: BodyValue, Value: &Value{Kind: ValueConst, Const: json.RawMessage("true")}}}}},
			},
		}},
		Async: []AsyncFlow{},
	}
}

// TriggerSpec returns a blank draft triggered by records, dates or a schedule; timezone is the schedule trigger's time zone, and now determines the first fire time.
func TriggerSpec(triggerType string, table *db.SLTable, fields []*db.SLField, timezone string, now time.Time) *Spec {
	spec := &Spec{Trigger: Trigger{Type: triggerType}, Steps: []Step{}, Async: []AsyncFlow{}}
	if triggerType == TriggerSchedule {
		loc, err := time.LoadLocation(timezone)
		if err != nil || timezone == "" {
			loc, timezone = time.UTC, "UTC"
		}
		next := now.In(loc).Truncate(time.Hour).Add(time.Hour)
		spec.Trigger.Schedule = &ScheduleTrigger{Start: next.Format(ScheduleLayout), Timezone: timezone, Repeat: RepeatDaily}
		return spec
	}
	r := &RecordTrigger{Match: "all"}
	if table != nil {
		r.TableUID = table.UID
	}
	if triggerType == TriggerDateReached {
		for _, f := range fields {
			if f.Type == db.DateTimeFieldType {
				r.DateFieldUID = f.UID
				break
			}
		}
	}
	spec.Trigger.Record = r
	if triggerType == TriggerCommentCreated {
		spec.Trigger.Comment = &CommentTrigger{}
	}
	return spec
}

// TaskSpec generates the draft reminding of the agent tasks of the table by a comment, which mentions who is responsible and the agent of a stalled task.
// tr translates the texts. It returns ErrTemplateFields if the table lacks the stage or the time of the progress.
func TaskSpec(template string, table *db.SLTable, fields db.SLFieldList, tr func(key string, args ...interface{}) string) (*Spec, error) {
	stage, progressAt := fields.ByRole(db.FieldRoleStage), fields.ByRole(db.FieldRoleProgressAt)
	if stage == nil || progressAt == nil {
		return nil, ErrTemplateFields
	}
	variable := func(path string) string { return "{{trigger.record." + path + "}}" }
	trigger := &RecordTrigger{TableUID: table.UID, DateFieldUID: progressAt.UID, Match: "all"}
	body := variable("responsible") + " "
	var stages []db.TaskStage
	switch template {
	case TemplateTaskStalled:
		trigger.Offset = 2 * 60
		stages = []db.TaskStage{db.TaskStageQueued, db.TaskStageWorking}
		if agent := fields.ByRole(db.FieldRoleAgent); agent != nil {
			trigger.Filters = append(trigger.Filters, Filter{FieldUID: agent.UID, Op: "not_empty"})
			body += variable("fields."+agent.UID) + " "
		}
		if stalled := fields.ByRole(db.FieldRoleStalled); stalled != nil {
			body += tr("workflow::task_stalled_hours", variable("fields."+stalled.UID))
		} else {
			body += tr("workflow::task_stalled")
		}
	case TemplateTaskWaiting:
		trigger.Offset = 24 * 60
		stages = []db.TaskStage{db.TaskStageAnswer, db.TaskStageReview, db.TaskStageBlocked, db.TaskStageFailed}
		body += tr("workflow::task_waiting")
	default:
		return nil, errors.Errorf("unknown template %q", template)
	}

	options := lo.FilterMap(stages, func(s db.TaskStage, _ int) (string, bool) {
		_, ok := optionUID(stage, string(s))
		return string(s), ok
	})
	if len(options) == 0 {
		return nil, ErrTemplateFields
	}
	trigger.Filters = append([]Filter{{FieldUID: stage.UID, Op: "in", Value: &Value{Kind: ValueConst, Const: marshalJSON(options)}}}, trigger.Filters...)
	return &Spec{
		Trigger: Trigger{Type: TriggerDateReached, Record: trigger},
		Steps: []Step{{ID: "comment", Type: StepComment, Config: &CommentConfig{
			TableUID: table.UID, RecordUID: varValue("trigger.record.uid"), Body: &Value{Kind: ValueTemplate, Template: body},
		}}},
		Async: []AsyncFlow{},
	}, nil
}

// paramForField returns a parameter matching the field's type.
func paramForField(field *db.SLField, key, source string) (Param, bool) {
	p := Param{ID: NewID("p"), Key: key, Source: source, Description: field.Label}
	switch field.Type {
	case db.TextFieldType, db.LongTextFieldType, db.URLFieldType:
		p.Type = TypeString
	case db.NumberFieldType:
		p.Type = TypeNumber
	case db.CheckboxFieldType:
		p.Type = TypeBoolean
	case db.DateTimeFieldType:
		p.Type = TypeDateTime
	case db.SingleSelectFieldType:
		p.Type = TypeEnum
		for _, o := range fieldOptions(field) {
			p.Options = append(p.Options, o.Name)
		}
		if len(p.Options) == 0 {
			p.Type = TypeString
		}
	case db.MultiSelectFieldType:
		p.Type, p.ItemType = TypeArray, TypeString
		for _, o := range fieldOptions(field) {
			p.Options = append(p.Options, o.Name)
		}
	case db.MemberFieldType:
		// The members are written by their emails or IDs.
		p.Type = TypeString
		if db.MemberOf(field).Multiple {
			p.Type, p.ItemType = TypeArray, TypeString
		}
	case db.RelationFieldType:
		// The records are written by their UIDs.
		p.Type = TypeString
		if db.RelationOf(field).Multiple {
			p.Type, p.ItemType = TypeArray, TypeString
		}
	default:
		return Param{}, false
	}
	return p, true
}

// TableSpec generates a ready-to-debug draft for a table: create writes a record and returns it, and query queries by conditions and returns a list.
func TableSpec(template string, table *db.SLTable, fields []*db.SLField) *Spec {
	base := slug(table.Name, '-')
	if base == "" {
		base = "records"
	}
	spec := BlankSpec("/" + base)
	spec.Steps = []Step{}

	used := map[string]bool{}
	keyFor := func(field *db.SLField, index int) string {
		key := slug(field.Label, '_')
		if key == "" || !paramKeyPattern.MatchString(key) {
			key = "field" + strconv.Itoa(index+1)
		}
		for base, n := key, 2; used[key]; n++ {
			key = base + strconv.Itoa(n)
		}
		used[key] = true
		return key
	}

	switch template {
	case TemplateCreate:
		create := &WriteConfig{TableUID: table.UID}
		for i, field := range fields {
			if !WritableField(field) {
				continue
			}
			p, ok := paramForField(field, keyFor(field, i), SourceBody)
			if !ok {
				continue
			}
			p.Required = i == 0
			spec.Trigger.API.Params = append(spec.Trigger.API.Params, p)
			create.Fields = append(create.Fields, FieldValue{FieldUID: field.UID, Value: *varValue("input." + p.Key)})
		}
		spec.Steps = append(spec.Steps, Step{ID: "create", Type: StepCreate, Config: create}, Step{
			ID: "respond", Type: StepResponse, Config: &ResponseConfig{
				Status: 201,
				Body: &Body{Type: BodyObject, Fields: []BodyField{
					{Key: "id", Value: Body{Type: BodyValue, Value: varValue("steps.create.record.uid")}},
					{Key: "createdAt", Value: Body{Type: BodyValue, Value: varValue("steps.create.record.createdAt")}},
				}},
			},
		})

	case TemplateQuery:
		spec.Trigger.API.Method = "GET"
		query := &QueryConfig{TableUID: table.UID, Match: "all", Limit: DefaultQueryLimit}
		item := &Body{Type: BodyObject, Fields: []BodyField{{Key: "id", Value: Body{Type: BodyValue, Value: varValue("item.uid")}}}}
		for i, field := range fields {
			if field.Type == db.FormulaFieldType || field.Type == db.AttachmentFieldType || field.Type.IsUnknown() {
				continue
			}
			key := keyFor(field, i)
			item.Fields = append(item.Fields, BodyField{Key: key, Value: Body{Type: BodyValue, Value: varValue("item.fields." + field.UID)}})
			// The first text field serves as an optional filter condition.
			if field.Type == db.TextFieldType && len(query.Filters) == 0 {
				p := Param{ID: NewID("p"), Key: key, Source: SourceQuery, Type: TypeString}
				spec.Trigger.API.Params = append(spec.Trigger.API.Params, p)
				query.Filters = append(query.Filters, Filter{FieldUID: field.UID, Op: "like", Value: varValue("input." + key)})
			}
		}
		spec.Steps = append(spec.Steps, Step{ID: "query", Type: StepQuery, Config: query}, Step{
			ID: "respond", Type: StepResponse, Config: &ResponseConfig{
				Status: 200,
				Body: &Body{Type: BodyObject, Fields: []BodyField{
					{Key: "total", Value: Body{Type: BodyValue, Value: varValue("steps.query.total")}},
					{Key: "records", Value: Body{Type: BodyMap, Source: varValue("steps.query.records"), Item: item}},
				}},
			},
		})
	}
	return spec
}
