// Package workflow defines, checks and executes workflows: step-by-step logic triggered by API requests, record changes, dates in records, or schedules.
package workflow

import (
	"encoding/json"
)

// Spec is the complete configuration of a workflow; the draft and every published revision each store a Spec.
type Spec struct {
	// Trigger defines the event and conditions that start the workflow.
	Trigger Trigger `json:"trigger"`
	// Steps is the main flow: executed synchronously to build the response for API triggers, and in the background for other triggers.
	Steps []Step `json:"steps"`
	// Async holds the flows an API trigger runs in the background after request events; empty for other triggers.
	Async []AsyncFlow `json:"async"`
	// Timezone is the IANA time zone in which formulas handle dates, e.g. Asia/Shanghai; UTC is used when it is empty or invalid.
	Timezone string `json:"timezone,omitempty"`
} // @name WorkflowSpec

// FormulaTimezone returns the time zone of the formulas: the schedule trigger's time zone takes precedence over Timezone.
func (s *Spec) FormulaTimezone() string {
	if s.Trigger.Type == TriggerSchedule && s.Trigger.Schedule != nil && s.Trigger.Schedule.Timezone != "" {
		return s.Trigger.Schedule.Timezone
	}
	return s.Timezone
}

// Trigger types.
const (
	TriggerAPI           = "api"
	TriggerRecordCreated = "record_created"
	TriggerRecordUpdated = "record_updated"
	TriggerRecordMatched = "record_matched"
	TriggerRecordDeleted = "record_deleted"
	TriggerDateReached   = "date_reached"
	TriggerSchedule      = "schedule"
	// TriggerCommentCreated fires when a comment is posted on a record of the table.
	TriggerCommentCreated = "comment_created"
)

// TriggerTypes lists the supported trigger types.
var TriggerTypes = []string{TriggerAPI, TriggerRecordCreated, TriggerRecordUpdated, TriggerRecordMatched, TriggerRecordDeleted, TriggerDateReached, TriggerSchedule, TriggerCommentCreated}

// IsRecordTrigger reports whether the trigger type fires on record creation, update or deletion.
func IsRecordTrigger(t string) bool {
	return t == TriggerRecordCreated || t == TriggerRecordUpdated || t == TriggerRecordMatched || t == TriggerRecordDeleted
}

// Trigger is the workflow trigger and keeps only the configuration matching Type; an empty Type means a new workflow has not chosen a trigger yet.
type Trigger struct {
	// Type is the trigger type, the other configuration matches it.
	Type string `json:"type" enums:",api,record_created,record_updated,record_matched,record_deleted,date_reached,schedule,comment_created"`
	// Name is the display name of the trigger node; when empty, the trigger type's name is shown.
	Name string `json:"name,omitempty"`
	// API is the request endpoint, authentication and parameters of an api trigger.
	API *APITrigger `json:"api,omitempty"`
	// Record is the table watched by record triggers, date_reached and comment_created.
	Record *RecordTrigger `json:"record,omitempty"`
	// Comment filters the comments of a comment_created trigger.
	Comment *CommentTrigger `json:"comment,omitempty"`
	// Schedule is the execution time of a schedule trigger.
	Schedule *ScheduleTrigger `json:"schedule,omitempty"`
} // @name WorkflowTrigger

// APITrigger is the endpoint that fires when an API request is received.
type APITrigger struct {
	// Method is GET, POST, PUT, PATCH or DELETE.
	Method string `json:"method"`
	// Path is a static path relative to the project, e.g. /leads.
	Path string `json:"path"`
	// Auth specifies whether callers must present an API key.
	Auth Auth `json:"auth"`
	// RateLimit configures the request limit per client IP address.
	RateLimit RateLimit `json:"rateLimit"`
	// Params declare how to read and validate request values exposed through input.
	Params []Param `json:"params"`
	// ParamErrorResponse overrides the response returned when parameter validation fails; string values in its body may contain placeholders of error, errors and run.id.
	ParamErrorResponse *ErrorResponse `json:"paramErrorResponse,omitempty"`
} // @name WorkflowAPITrigger

// RecordTrigger is the table and conditions of a record trigger.
type RecordTrigger struct {
	// TableUID identifies the table watched by the trigger.
	TableUID string `json:"tableUID"`
	// Fields are the field UIDs watched by record_updated; empty means any field.
	Fields []string `json:"fields,omitempty"`
	// Filters are constant conditions on the record. The record_matched trigger requires at least one.
	Filters []Filter `json:"filters,omitempty"`
	// Match determines whether all filters or any one filter must match.
	Match string `json:"match,omitempty" enums:"all,any"`
	// DateFieldUID identifies the date field that determines when date_reached fires.
	DateFieldUID string `json:"dateFieldUID,omitempty"`
	// Offset shifts the trigger time in minutes relative to the date field. Negative values fire earlier.
	Offset int `json:"offset,omitempty"`
} // @name WorkflowRecordTrigger

// Comment author kinds of comment_created triggers.
const (
	CommentAuthorHuman = "human"
	CommentAuthorBot   = "bot"
)

// CommentTrigger filters the comments of a comment_created trigger; the comments written by workflows only match without an author kind.
type CommentTrigger struct {
	// AuthorKind is human or bot, empty for any author.
	AuthorKind string `json:"authorKind,omitempty" enums:",human,bot"`
	// MentionedBotID only matches the comments mentioning the bot, 0 for any comment.
	MentionedBotID int64 `json:"mentionedBotId,omitempty"`
} // @name WorkflowCommentTrigger

// Repeat modes of schedule triggers.
const (
	RepeatNone     = "none"
	RepeatMinutes  = "minutes"
	RepeatHours    = "hours"
	RepeatDaily    = "daily"
	RepeatWorkdays = "workdays"
	RepeatWeekly   = "weekly"
	RepeatMonthly  = "monthly"
)

// ScheduleTrigger runs from Start and repeats per Repeat, with times interpreted in Timezone.
type ScheduleTrigger struct {
	// Start is the local time of the first run, formatted as 2006-01-02T15:04.
	Start string `json:"start"`
	// Timezone is the time zone used to interpret the local start time and subsequent runs.
	Timezone string `json:"timezone"`
	// Repeat selects the recurrence rule, or none for a single run.
	Repeat string `json:"repeat" enums:"none,minutes,hours,daily,workdays,weekly,monthly"`
	// Interval is the interval for minutes and hours; a minute interval is at least 5.
	Interval int `json:"interval,omitempty"`
	// Weekdays are the days of the week for weekly runs; 0 is Sunday.
	Weekdays []int `json:"weekdays,omitempty"`
} // @name WorkflowScheduleTrigger

// Authentication types.
const (
	AuthNone   = "none"
	AuthAPIKey = "api_key"
)

// Auth is how callers authenticate.
type Auth struct {
	// Type is none or api_key; the key is passed via X-API-Key or Authorization: Bearer.
	Type string `json:"type" enums:"none,api_key"`
	// ErrorResponse overrides the response returned when the API key is missing or invalid.
	ErrorResponse *ErrorResponse `json:"errorResponse,omitempty"`
} // @name WorkflowAuth

// RateLimit limits requests per client IP within a fixed window.
type RateLimit struct {
	// Enabled turns on the per-IP request limit for the API trigger.
	Enabled bool `json:"enabled"`
	// Limit is the maximum number of requests allowed per window.
	Limit int `json:"limit"`
	// Window is the window length in seconds.
	Window int `json:"window"`
	// ErrorResponse overrides the response returned when the request limit is exceeded.
	ErrorResponse *ErrorResponse `json:"errorResponse,omitempty"`
} // @name WorkflowRateLimit

// ErrorResponse is a JSON response returned before the workflow starts.
type ErrorResponse struct {
	// Status is the HTTP status code returned with the error body.
	Status int `json:"status"`
	// Body keeps JSON as text so incomplete edits can still be saved in drafts.
	Body string `json:"body"`
} // @name WorkflowErrorResponse

func (r *ErrorResponse) validStatus() bool {
	return r.Status >= 200 && r.Status <= 599 && r.Status != 204 && r.Status != 205 && r.Status != 304
}

// Parameter sources.
const (
	SourceQuery  = "query"
	SourceHeader = "header"
	SourceBody   = "body"
)

// Parameter types.
const (
	TypeString   = "string"
	TypeNumber   = "number"
	TypeInteger  = "integer"
	TypeBoolean  = "boolean"
	TypeDate     = "date"
	TypeDateTime = "datetime"
	TypeEnum     = "enum"
	TypeArray    = "array"
)

// Formats of string parameters.
const (
	FormatEmail = "email"
	FormatURL   = "url"
	FormatPhone = "phone"
)

// Param is a declared request parameter whose validated value is referenced as input.<key>.
type Param struct {
	// ID is the stable identifier of the parameter; renaming the parameter does not change it.
	ID string `json:"id"`
	// Key is the parameter's name in its source, e.g. a JSON property name or a query parameter name.
	Key string `json:"key"`
	// Source selects the query string, HTTP headers, or JSON body as the input location.
	Source string `json:"source" enums:"query,header,body"`
	// Type determines how to decode and validate the supplied value.
	Type string `json:"type" enums:"string,number,integer,boolean,date,datetime,enum,array"`
	// ItemType is the array element type, string or number.
	ItemType string `json:"itemType,omitempty" enums:"string,number"`
	// Required rejects a missing or null value and disallows empty strings.
	Required bool `json:"required"`
	// Description explains the parameter's purpose to API callers.
	Description string `json:"description,omitempty"`
	// Default is filled in only when the parameter is missing and must match the type.
	Default json.RawMessage `json:"default,omitempty" swaggertype:"object"`

	// MinLength sets the minimum number of characters in a string.
	MinLength *int `json:"minLength,omitempty"`
	// MaxLength sets the maximum number of characters in a string.
	MaxLength *int `json:"maxLength,omitempty"`
	// Min sets the inclusive lower bound for a numeric value.
	Min *float64 `json:"min,omitempty"`
	// Max sets the inclusive upper bound for a numeric value.
	Max *float64 `json:"max,omitempty"`
	// MaxItems limits the number of elements in an array.
	MaxItems *int `json:"maxItems,omitempty"`
	// Pattern is the regular expression a string must match.
	Pattern string `json:"pattern,omitempty"`
	// Format applies an additional email, URL, or phone number check to a string.
	Format string `json:"format,omitempty" enums:"email,url,phone"`
	// Options are the allowed enum values; when non-empty, they also constrain the elements of string arrays.
	Options []string `json:"options,omitempty"`
	// Message replaces the default message of any error of the parameter.
	Message string `json:"message,omitempty"`
	// Messages replace the messages of specific error codes, e.g. {"format": "invalid phone number"}, and take precedence over Message.
	Messages map[string]string `json:"messages,omitempty"`
} // @name WorkflowParam

// Step types.
const (
	StepQuery     = "query"
	StepCreate    = "create"
	StepUpdate    = "update"
	StepCondition = "condition"
	StepResponse  = "response"
	StepEmail     = "email"
	StepHTTP      = "http"
	StepComment   = "comment"
	// StepAgent gives a task to a bot and waits for its result, and StepAsk asks the people and waits for the answer.
	StepAgent = "agent"
	StepAsk   = "ask"
)

// Step is a node in a flow, its output is referenced as steps.<id>.
type Step struct {
	// ID identifies the step in the flow, its output is referenced as steps.<id>.
	ID string `json:"id"`
	// Type is a built-in module (query, create, update, condition, response, email, http, comment, agent, ask) or an installed plugin (plugin:<id>).
	Type string `json:"type"`
	// Name is the display name of the node; when empty, the module's name is shown.
	Name string `json:"name,omitempty"`
	// Config is the module configuration defined by the DSL of the type (see ModuleDef), decoded as the matching *XxxConfig.
	Config interface{} `json:"config" swaggertype:"object"`
	// Then is the branch of a branching module taken when it matches.
	Then []Step `json:"then,omitempty"`
	// Else is the branch of a branching module taken otherwise.
	Else []Step `json:"else,omitempty"`
} // @name WorkflowStep

// Value kinds.
const (
	ValueConst    = "const"
	ValueVar      = "var"
	ValueTemplate = "template"
	// ValueFormula is a formula that references variables as {path}.
	ValueFormula = "formula"
)

// Value is a constant, a variable reference (e.g. input.email), or a text template with {{variable}} placeholders.
type Value struct {
	Kind     string          `json:"kind" enums:"const,var,template,formula"`
	Const    json.RawMessage `json:"const,omitempty" swaggertype:"object"`
	Var      string          `json:"var,omitempty"`
	Template string          `json:"template,omitempty"`
	Formula  string          `json:"formula,omitempty"`
} // @name WorkflowValue

// Filter compares a record field; the value is passed as a query parameter.
type Filter struct {
	FieldUID string `json:"fieldUID"`
	Op       string `json:"op" enums:"eq,neq,gt,gte,lt,lte,like,in,nin,empty,not_empty"`
	Value    *Value `json:"value,omitempty"`
} // @name WorkflowFilter

// Sort orders records by a field.
type Sort struct {
	FieldUID string `json:"fieldUID"`
	Order    string `json:"order" enums:"asc,desc"`
} // @name WorkflowSort

// FieldValue maps a value to a field.
type FieldValue struct {
	FieldUID string `json:"fieldUID"`
	Value    Value  `json:"value"`
} // @name WorkflowFieldValue

// Condition compares two values.
type Condition struct {
	Left  Value  `json:"left"`
	Op    string `json:"op" enums:"eq,neq,gt,gte,lt,lte,contains,not_contains,empty,not_empty"`
	Right *Value `json:"right,omitempty"`
} // @name WorkflowCondition

// Header is a response or request header.
type Header struct {
	Name  string `json:"name"`
	Value Value  `json:"value"`
} // @name WorkflowHeader

// Body node types.
const (
	BodyObject = "object"
	BodyValue  = "value"
	BodyMap    = "map"
)

// Body is a node of a structured JSON body; numbers, booleans and arrays keep their original types.
type Body struct {
	// Type selects how to build this part of the body from an object, a value, or an array mapping.
	Type string `json:"type" enums:"object,value,map"`
	// Fields are the properties of an object.
	Fields []BodyField `json:"fields,omitempty"`
	// Value is the value of a value node.
	Value *Value `json:"value,omitempty"`
	// Source is the array a map node iterates over.
	Source *Value `json:"source,omitempty"`
	// Item defines how to transform each source element using the variable item.
	Item *Body `json:"item,omitempty"`
} // @name WorkflowBody

// BodyField is a property of an object body.
type BodyField struct {
	Key   string `json:"key"`
	Value Body   `json:"value"`
} // @name WorkflowBodyField

// Events that start the async flows of an API trigger.
const (
	// EventRequestReceived fires after routing, authentication, rate limiting and request parsing pass, but before parameter validation; it is saved in a separate transaction, so it runs even if later processing fails.
	EventRequestReceived = "request_received"
	// EventSucceeded fires when the sync flow succeeds and is saved in the same transaction as the business data.
	EventSucceeded = "succeeded"
)

// MainFlow is the flow ID of jobs that run the main flow in the background.
const MainFlow = "main"

// AsyncFlow runs in the background at least once after its event.
type AsyncFlow struct {
	ID    string `json:"id"`
	Name  string `json:"name,omitempty"`
	Event string `json:"event" enums:"request_received,succeeded"`
	Steps []Step `json:"steps"`
} // @name WorkflowAsyncFlow

// ParseSpec decodes a Spec from JSON, fills missing collections with empty ones, and keeps only the configuration matching the trigger type.
func ParseSpec(raw []byte) (*Spec, error) {
	var spec Spec
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &spec); err != nil {
			return nil, err
		}
	}
	spec.Normalize()
	return &spec, nil
}

// Normalize fills in empty collections and clears configuration unrelated to the trigger type: non-API triggers have no request endpoint or async flows.
func (s *Spec) Normalize() {
	if s.Steps == nil {
		s.Steps = []Step{}
	}
	if s.Async == nil {
		s.Async = []AsyncFlow{}
	}
	t := &s.Trigger
	switch t.Type {
	case "":
		t.API, t.Record, t.Schedule = nil, nil, nil
		s.Async = []AsyncFlow{}
	case TriggerAPI:
		if t.API == nil {
			t.API = &APITrigger{Method: "POST", Auth: Auth{Type: AuthNone}, RateLimit: RateLimit{Limit: 60, Window: 60}}
		}
		if t.API.Params == nil {
			t.API.Params = []Param{}
		}
		t.Record, t.Schedule = nil, nil
	case TriggerSchedule:
		if t.Schedule == nil {
			t.Schedule = &ScheduleTrigger{Repeat: RepeatDaily}
		}
		t.API, t.Record = nil, nil
		s.Async = []AsyncFlow{}
	default:
		if t.Record == nil {
			t.Record = &RecordTrigger{}
		}
		t.API, t.Schedule = nil, nil
		s.Async = []AsyncFlow{}
	}
	if t.Type != TriggerCommentCreated {
		t.Comment = nil
	} else if t.Comment == nil {
		t.Comment = &CommentTrigger{}
	}
	s.AllSteps(func(step *Step) {
		def := moduleDef(step.Type)
		if def == nil {
			return
		}
		if !def.Branches {
			step.Then, step.Else = nil, nil
		}
		if step.Config == nil {
			if impl, ok := moduleImpls[step.Type]; ok {
				step.Config = impl.newConfig()
			} else {
				step.Config = json.RawMessage(`{}`)
			}
		}
	})
}

// IsAPI reports whether the workflow is triggered by API requests.
func (s *Spec) IsAPI() bool {
	return s.Trigger.Type == TriggerAPI && s.Trigger.API != nil
}

// Params returns the parameters declared by the API trigger; it returns nil for other triggers.
func (s *Spec) Params() []Param {
	if !s.IsAPI() {
		return nil
	}
	return s.Trigger.API.Params
}

// WalkSteps visits every step in the flow depth-first, including branches.
func WalkSteps(steps []Step, fn func(step *Step)) {
	for i := range steps {
		fn(&steps[i])
		WalkSteps(steps[i].Then, fn)
		WalkSteps(steps[i].Else, fn)
	}
}

// AllSteps visits all steps of the main flow and the async flows.
func (s *Spec) AllSteps(fn func(step *Step)) {
	WalkSteps(s.Steps, fn)
	for i := range s.Async {
		WalkSteps(s.Async[i].Steps, fn)
	}
}

// WriteTables returns the UIDs of the tables the main flow writes records or comments to, they are locked in ID order before the flow runs.
func (s *Spec) WriteTables() []string {
	var uids []string
	seen := map[string]bool{}
	WalkSteps(s.Steps, func(step *Step) {
		if uid := step.Table(); (step.Type == StepCreate || step.Type == StepUpdate || step.Type == StepComment) && uid != "" && !seen[uid] {
			seen[uid] = true
			uids = append(uids, uid)
		}
	})
	return uids
}

// Param returns the parameter with the given ID, or nil if none exists.
func (s *Spec) Param(id string) *Param {
	for i, p := range s.Params() {
		if p.ID == id {
			return &s.Trigger.API.Params[i]
		}
	}
	return nil
}
