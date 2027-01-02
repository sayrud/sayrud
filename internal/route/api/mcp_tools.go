package api

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/samber/lo"

	"github.com/wuhan005/sayrud/internal/collab"
	"github.com/wuhan005/sayrud/internal/db"
	"github.com/wuhan005/sayrud/internal/dbutil"
	"github.com/wuhan005/sayrud/internal/dto"
	"github.com/wuhan005/sayrud/internal/eventstream"
	"github.com/wuhan005/sayrud/internal/i18n"
	"github.com/wuhan005/sayrud/internal/workflow"
)

// mcpTools are all the tools, the token of a request decides which are offered.
var mcpTools = []mcpTool{
	newMCPReadTool("list_projects", db.AccessTokenScopeRead,
		"List the projects you can access with your role in each: a viewer reads and comments, an editor and above also writes records.",
		(*mcpCaller).listProjects),
	newMCPReadTool("list_tables", db.AccessTokenScopeRead,
		"List the tables of a project in sidebar order.",
		(*mcpCaller).listTables),
	newMCPReadTool("list_members", db.AccessTokenScopeRead,
		"List the members of a project, to name the user IDs in records, timelines and events, to fill the member fields, and to mention someone in a comment.",
		(*mcpCaller).listMembers),
	newMCPReadTool("get_table_schema", db.AccessTokenScopeRead,
		"Get the fields of a table: UIDs, types and select options. Call it before reading or writing records.",
		(*mcpCaller).getTableSchema),
	newMCPReadTool("query_records", db.AccessTokenScopeRead,
		"Query the records of a table, the newest first by default. A value over 1 KiB is replaced by a preview under truncated, read it with get_record. The values of formula fields are not returned.",
		(*mcpCaller).queryRecords),
	newMCPReadTool("get_record", db.AccessTokenScopeRead,
		"Get a record with its complete values. Pass fields to read only the ones you need.",
		(*mcpCaller).getRecord),
	newMCPReadTool("get_record_timeline", db.AccessTokenScopeRead,
		"Read the comments and the field changes of a record in one timeline, the newest first by default. Read an item with truncated: true in full with get_timeline_item.",
		(*mcpCaller).getRecordTimeline),
	newMCPReadTool("get_timeline_item", db.AccessTokenScopeRead,
		"Get the full text of a comment, or the complete old and new values of a change, by its ID in the timeline.",
		(*mcpCaller).getTimelineItem),
	newMCPReadTool("get_reference", db.AccessTokenScopeRead,
		"Look up the title and the stage of a record by a link referring to it (/base/...?record=...&ref=...), also in a project which you have no access to. "+
			"It tells nothing else of the record: ask the people there if you need more.",
		(*mcpCaller).getReference),
	newMCPReadTool("read_events", db.AccessTokenScopeEvents,
		"Read what happened in a project after a cursor, in order: records and comments created, updated and deleted, and tables deleted. "+
			"Without after it returns no events but the current position as next: keep next and pass it as after to get what happened since. "+
			"addressed lists the bots mentioned, newly assigned or asked for something, and agents the ones working on the task: with mine you only read what concerns you. record.action is someone asking for something about a task, e.g. to stop or to retry it: "+
			"nothing has changed yet, so do it and report, or comment why not. "+
			"Read an event with truncated: true in full with get_event, and a comment with get_timeline_item.",
		(*mcpCaller).readEvents),
	newMCPReadTool("get_event", db.AccessTokenScopeEvents,
		"Get an event with the complete values of its changed fields.",
		(*mcpCaller).getEvent),
	newMCPWriteTool("create_record",
		"Create a record, the fields left out of data take their default values. The result is a summary like in query_records.", false,
		(*mcpCaller).createRecord),
	newMCPWriteTool("update_record",
		"Change some fields of a record, the fields not in data keep their values. The result is a summary like in query_records.", true,
		(*mcpCaller).updateRecord),
	newMCPWriteTool("add_comment",
		"Comment on a record as yourself, or reply to a comment. The people and the bots you mention are told.", false,
		(*mcpCaller).addComment),
	newMCPWriteTool("write_report",
		"Report on a task you work on, as a comment on its record. In a table of agent tasks it also updates the stage, the latest report and the outcome, so do not write those fields yourself. "+
			"Report progress sparingly: people read the board to find what needs them.", false,
		(*mcpCaller).writeReport).forBots(),
	newMCPWriteTool("ask_question",
		"Ask the people one concrete question which you can not go on without, with the answers to choose from. The record has one pending question at most: a new one replaces it, "+
			"and in a table of agent tasks the task waits for the answer. Someone answers with a reply: it comes as a comment.created event with answers and your ID in addressed, "+
			"or read the question again with get_timeline_item.", false,
		(*mcpCaller).askQuestion).forBots(),
	newMCPWriteTool("close_question",
		"Close your pending question: withdraw it when you no longer need the answer, or pass the reply if someone answered with a text instead of an option.", false,
		(*mcpCaller).closeQuestion).forBots(),
	newMCPReadTool("list_credentials", db.AccessTokenScopeRead,
		"List the credentials of a project which you can send HTTP requests with, and the hosts and the methods they are for. You never see the credentials themselves.",
		(*mcpCaller).listCredentials).forBots(),
	newMCPTool("send_http_request", db.AccessTokenScopeWrite,
		"Send an HTTP request to a service with a credential from list_credentials, which is added for you. Tell the record you do it for: every request is recorded. "+
			"Redirects are not followed, and the credential is replaced by *** in the response. With an error the service may still have carried out the request: check before you send it again.",
		&mcp.ToolAnnotations{IdempotentHint: true, DestructiveHint: lo.ToPtr(true), OpenWorldHint: lo.ToPtr(true)},
		onceMCP("send_http_request", (*mcpCaller).sendHTTPRequest)).forBots(),
}

// mcpPageSize is the number of the projects or the tables of a page.
const mcpPageSize = 50

type mcpProjectInput struct {
	ProjectUID string `json:"projectUID" jsonschema:"UID of the project, from list_projects"`
}

type mcpTableInput struct {
	mcpProjectInput
	TableUID string `json:"tableUID" jsonschema:"UID of the table, from list_tables"`
}

type mcpRecordInput struct {
	mcpTableInput
	RecordUID string `json:"recordUID" jsonschema:"UID of the record, from query_records"`
}

type mcpPageInput struct {
	Page int `json:"page,omitempty" jsonschema:"Page number from 1, a page has 50 items"`
}

// mcpProject is a project with the role that takes effect.
type mcpProject struct {
	UID        string `json:"uid"`
	Name       string `json:"name"`
	Role       string `json:"role"`
	TableCount int64  `json:"tableCount"`
}

type mcpProjects struct {
	Projects []mcpProject `json:"projects"`
	Total    int64        `json:"total"`
}

func (c *mcpCaller) listProjects(in mcpPageInput) (interface{}, error) {
	options := projectListOptions(c.user, c.token)
	options.Pagination = dbutil.Pagination{Page: in.Page, PageSize: mcpPageSize}
	projects, total, err := db.Projects.ListByUserID(c.ctx, c.user.ID, options)
	if err != nil {
		return nil, errors.Wrap(err, "list projects")
	}
	counts, err := db.SLTables.CountByProjectIDs(c.ctx, lo.Map(projects, func(p *db.Project, _ int) int64 { return p.ID }))
	if err != nil {
		return nil, errors.Wrap(err, "count tables")
	}
	// A token is not raised by the system admin, so the own role is the one that takes effect.
	roles, err := ownProjectRoles(c.ctx, projects, c.user)
	if err != nil {
		return nil, errors.Wrap(err, "get project roles")
	}
	return mcpProjects{
		Projects: lo.Map(projects, func(p *db.Project, _ int) mcpProject {
			return mcpProject{
				UID:        p.UID,
				Name:       p.Name,
				Role:       string(roles[p.ID]),
				TableCount: counts[p.ID],
			}
		}),
		Total: total,
	}, nil
}

type mcpListTablesInput struct {
	mcpProjectInput
	mcpPageInput
}

type mcpTable struct {
	UID  string `json:"uid"`
	Name string `json:"name"`
}

type mcpTables struct {
	Tables []mcpTable `json:"tables"`
	Total  int64      `json:"total"`
}

func (c *mcpCaller) listTables(in mcpListTablesInput) (interface{}, error) {
	project, err := c.project(in.ProjectUID, db.ProjectRoleViewer)
	if err != nil {
		return nil, err
	}
	tables, total, err := db.SLTables.Query(c.ctx, db.QuerySLTableOptions{
		ProjectID:  project.ID,
		Pagination: dbutil.Pagination{Page: in.Page, PageSize: mcpPageSize},
	})
	if err != nil {
		return nil, errors.Wrap(err, "list tables")
	}
	return mcpTables{
		Tables: lo.Map(tables, func(t *db.SLTable, _ int) mcpTable { return mcpTable{UID: t.UID, Name: t.Name} }),
		Total:  total,
	}, nil
}

type mcpMember struct {
	UserID int64  `json:"userId"`
	Name   string `json:"name"`
	Role   string `json:"role"`
	IsBot  bool   `json:"isBot"`
}

type mcpMembers struct {
	Members []mcpMember `json:"members"`
}

func (c *mcpCaller) listMembers(in mcpProjectInput) (interface{}, error) {
	project, err := c.project(in.ProjectUID, db.ProjectRoleViewer)
	if err != nil {
		return nil, err
	}
	members, err := db.ProjectMembers.ListByProjectID(c.ctx, project.ID)
	if err != nil {
		return nil, errors.Wrap(err, "list members")
	}
	members = append([]*db.ProjectMember{{UserID: project.OwnerUserID, Role: db.ProjectRoleOwner}}, members...)
	users, err := db.Users.ListByIDs(c.ctx, lo.Map(members, func(m *db.ProjectMember, _ int) int64 { return m.UserID }))
	if err != nil {
		return nil, errors.Wrap(err, "list users")
	}
	byID := lo.KeyBy(users, func(u *db.User) int64 { return u.ID })
	resp := mcpMembers{Members: make([]mcpMember, 0, len(members))}
	for _, m := range members {
		if user, ok := byID[m.UserID]; ok {
			resp.Members = append(resp.Members, mcpMember{
				UserID: user.ID,
				Name:   user.UserName,
				Role:   string(m.Role),
				IsBot:  user.IsBot(),
			})
		}
	}
	return resp, nil
}

type mcpOption struct {
	UID  string `json:"uid"`
	Name string `json:"name"`
}

type mcpField struct {
	// UID identifies the field in record values and tool arguments.
	UID string `json:"uid"`
	// Label is the column heading shown to collaborators.
	Label string `json:"label"`
	// Type determines how a tool should interpret the field's values.
	Type string `json:"type"`
	// ReadOnly marks formula and system fields and fields the token cannot write.
	ReadOnly bool `json:"readOnly,omitempty"`
	// Writers are the kinds of the writers a field is restricted to.
	Writers []db.WriterKind `json:"writers,omitempty"`
	// Generated marks the fields whose values are written by a field shortcut.
	Generated bool `json:"generated,omitempty"`
	// Role is the part of the field in a table of agent tasks.
	Role db.FieldRole `json:"role,omitempty"`
	// Multiple allows more than one user in a member field, or more than one record in a relation field.
	Multiple bool `json:"multiple,omitempty"`
	// BotsOnly only allows the bots in a member field.
	BotsOnly bool `json:"botsOnly,omitempty"`
	// LinkedTableUID identifies the table linked by a relation field.
	LinkedTableUID string `json:"linkedTableUID,omitempty"`
	// TwoWay reports whether the linked table has a field linking back.
	TwoWay bool `json:"twoWay,omitempty"`
	// Format is how the web app displays the numbers and the dates.
	Format string `json:"format,omitempty"`
	// Options are the choices available for a select field.
	Options []mcpOption `json:"options,omitempty"`
}

type mcpTableSchema struct {
	Table  mcpTable   `json:"table"`
	Fields []mcpField `json:"fields"`
}

func (c *mcpCaller) getTableSchema(in mcpTableInput) (interface{}, error) {
	_, table, err := c.table(in, db.ProjectRoleViewer)
	if err != nil {
		return nil, err
	}
	fields, err := db.SLFields.ListByTableID(c.ctx, table.ID)
	if err != nil {
		return nil, errors.Wrap(err, "list fields")
	}
	return mcpTableSchema{
		Table: mcpTable{UID: table.UID, Name: table.Name},
		Fields: lo.Map(fields, func(f *db.SLField, _ int) mcpField {
			return toMCPField(f, lo.Ternary(c.user.IsBot(), db.WriterBot, db.WriterHuman))
		}),
	}, nil
}

func toMCPField(f *db.SLField, kind db.WriterKind) mcpField {
	field := mcpField{
		UID:       f.UID,
		Label:     f.Label,
		Type:      string(f.Type),
		ReadOnly:  f.Type.IsSystem() || f.Type == db.FormulaFieldType || !f.WritableBy(kind),
		Writers:   f.Writers,
		Generated: f.Shortcut != nil,
		Role:      f.Role,
	}
	if f.Type == db.MemberFieldType {
		member := db.MemberOf(f)
		field.Multiple, field.BotsOnly = member.Multiple, member.BotsOnly
	}
	if f.Type == db.RelationFieldType {
		relation := db.RelationOf(f)
		field.Multiple, field.LinkedTableUID, field.TwoWay = relation.Multiple, relation.TableUID, relation.TwoWay
	}
	metadata, _ := f.Metadata.Data().(map[string]interface{})
	field.Format, _ = metadata["format"].(string)
	options, _ := metadata["options"].([]interface{})
	for _, raw := range options {
		option, _ := raw.(map[string]interface{})
		uid, _ := option["uid"].(string)
		name, _ := option["name"].(string)
		field.Options = append(field.Options, mcpOption{UID: uid, Name: name})
	}
	return field
}

// mcpRecord is a record in the format of the REST API, the large values are moved from its data to Truncated.
type mcpRecord struct {
	*dto.Record
	Truncated map[string]mcpTruncated `json:"truncated,omitempty"`
}

type mcpTruncated struct {
	// Preview is the beginning of the value as text.
	Preview string `json:"preview"`
	// Bytes is the size of the complete value as JSON.
	Bytes int `json:"bytes"`
}

// summarizeRecord returns the record with the values of the fields, cut by the same limits as the timeline and the event stream.
func (c *mcpCaller) summarizeRecord(table *db.SLTable, fields []*db.SLField, record *db.SLRecord) mcpRecord {
	summary := mcpRecord{Record: dto.ToRecord(table, record)}
	summary.Data = lo.PickByKeys(summary.Data, lo.Map(fields, func(f *db.SLField, _ int) string { return f.UID }))
	raw := map[string]json.RawMessage{}
	_ = json.Unmarshal(record.Data, &raw)
	boolText := func(v bool) string { return c.tr(lo.Ternary(v, "common::yes", "common::no")) }
	for _, field := range fields {
		value := raw[field.UID]
		if len(value) <= eventstream.ValueLimit {
			continue
		}
		preview, _ := eventstream.TruncateText(eventstream.ValueText(field, value, boolText, nil), eventstream.SummaryLength)
		if summary.Truncated == nil {
			summary.Truncated = map[string]mcpTruncated{}
		}
		summary.Truncated[field.UID] = mcpTruncated{Preview: preview, Bytes: len(value)}
		delete(summary.Data, field.UID)
	}
	return summary
}

// fields returns the fields of the UIDs, all the fields of the table if there are none.
func (c *mcpCaller) fields(table *db.SLTable, uids []string) ([]*db.SLField, error) {
	fields, err := db.SLFields.ListByTableID(c.ctx, table.ID)
	if err != nil {
		return nil, errors.Wrap(err, "list fields")
	}
	if len(uids) == 0 {
		return fields, nil
	}
	byUID := lo.KeyBy(fields, func(f *db.SLField) string { return f.UID })
	selected := make([]*db.SLField, 0, len(uids))
	for _, uid := range uids {
		field, ok := byUID[uid]
		if !ok {
			return nil, errors.Wrapf(db.ErrSLFieldNotFound, "field %q", uid)
		}
		selected = append(selected, field)
	}
	return selected, nil
}

type mcpQueryRecordsInput struct {
	mcpTableInput
	Filter []mcpFilter `json:"filter,omitempty" jsonschema:"Conditions a record must all match"`
	Order  []mcpSort   `json:"order,omitempty" jsonschema:"Sort keys in order"`
	Fields []string    `json:"fields,omitempty" jsonschema:"UIDs of the fields to return, all if absent"`
	Limit  mcpLimit    `json:"limit,omitempty" jsonschema:"Number of records, 20 by default"`
	Offset int         `json:"offset,omitempty" jsonschema:"Number of records to skip, nextOffset of the previous page"`
}

type mcpFilter struct {
	mcpCondition
	Or []mcpCondition `json:"or,omitempty" jsonschema:"Alternatives, the condition is met if it or any of them is"`
}

type mcpCondition struct {
	FieldUID  string             `json:"fieldUID"`
	Operation db.FilterOperation `json:"operation" jsonschema:"like finds a part of a text, long_text or url. For multi_select, member and relation fields eq and in mean contains"`
	Value     string             `json:"value,omitempty" jsonschema:"A single value, or for in and nin a JSON array such as [\"a\",\"b\"]. Dates are RFC 3339, users are IDs or @me for yourself, relations are record UIDs. Leave it out for empty and not_empty"`
}

func (c mcpCondition) filter() db.QuerySLRecordsFilter {
	return db.QuerySLRecordsFilter{FieldUID: c.FieldUID, Operation: c.Operation, Value: c.Value}
}

type mcpSort struct {
	FieldUID string   `json:"fieldUID"`
	Order    mcpOrder `json:"order,omitempty" jsonschema:"asc by default"`
}

type mcpRecords struct {
	// Records are the matching records on the current page.
	Records []mcpRecord `json:"records"`
	// Total counts all matching records before pagination.
	Total int64 `json:"total"`
	// NextOffset reads the next page, absent on the last one.
	NextOffset int `json:"nextOffset,omitempty"`
}

func (c *mcpCaller) queryRecords(in mcpQueryRecordsInput) (interface{}, error) {
	_, table, err := c.table(in.mcpTableInput, db.ProjectRoleViewer)
	if err != nil {
		return nil, err
	}
	fields, err := c.fields(table, in.Fields)
	if err != nil {
		return nil, err
	}
	offset := max(in.Offset, 0)
	records, total, err := db.SLRecords.Query(c.ctx, table.ID, db.QuerySLRecordsOptions{
		Filter: lo.Map(in.Filter, func(f mcpFilter, _ int) db.QuerySLRecordsFilter {
			filter := f.filter()
			filter.Or = lo.Map(f.Or, func(c mcpCondition, _ int) db.QuerySLRecordsFilter { return c.filter() })
			return filter
		}),
		Order: lo.Map(in.Order, func(s mcpSort, _ int) db.QuerySLRecordsSort {
			return db.QuerySLRecordsSort{FieldUID: s.FieldUID, Order: string(s.Order)}
		}),
		Limit:         in.Limit.value(),
		Offset:        offset,
		CurrentUserID: c.user.ID,
	})
	if err != nil {
		return nil, err
	}
	resp := mcpRecords{
		Records: lo.Map(records, func(r *db.SLRecord, _ int) mcpRecord { return c.summarizeRecord(table, fields, r) }),
		Total:   total,
	}
	if next := offset + len(records); int64(next) < total {
		resp.NextOffset = next
	}
	return resp, nil
}

type mcpGetRecordInput struct {
	mcpRecordInput
	Fields []string `json:"fields,omitempty" jsonschema:"UIDs of the fields to return, all if absent"`
}

func (c *mcpCaller) getRecord(in mcpGetRecordInput) (interface{}, error) {
	_, table, record, err := c.record(in.mcpRecordInput, db.ProjectRoleViewer)
	if err != nil {
		return nil, err
	}
	resp := dto.ToRecord(table, record)
	if len(in.Fields) > 0 {
		if _, err := c.fields(table, in.Fields); err != nil {
			return nil, err
		}
		resp.Data = lo.PickByKeys(resp.Data, in.Fields)
	}
	return resp, nil
}

type mcpTimelineInput struct {
	mcpRecordInput
	Cursor string   `json:"cursor,omitempty" jsonschema:"nextCursor of the previous page"`
	Order  mcpOrder `json:"order,omitempty" jsonschema:"desc for the newest first, the default, or asc for the oldest first"`
	Limit  mcpLimit `json:"limit,omitempty" jsonschema:"Number of items, 20 by default"`
}

func (c *mcpCaller) getRecordTimeline(in mcpTimelineInput) (interface{}, error) {
	project, table, record, err := c.record(in.mcpRecordInput, db.ProjectRoleViewer)
	if err != nil {
		return nil, err
	}
	cursor, err := decodeTimelineCursor(in.Cursor)
	if err != nil {
		return nil, i18n.Errorf("record::invalid_cursor")
	}
	reader := &timelineReader{
		DB:      c.db,
		Project: project,
		Table:   table,
		Record:  record,
		Tr:      c.tr,
	}
	resp, err := reader.Read(c.ctx, cursor, in.Order == "asc", in.Limit.value())
	if err != nil {
		return nil, errors.Wrap(err, "read timeline")
	}
	return resp, nil
}

type mcpTimelineItemInput struct {
	mcpRecordInput
	ItemID mcpTimelineItemID `json:"itemId" jsonschema:"ID of the item in the timeline, e.g. comment:12 or change:34. For a comment of an event, comment: and its ID"`
}

func (c *mcpCaller) getTimelineItem(in mcpTimelineItemInput) (interface{}, error) {
	_, _, record, err := c.record(in.mcpRecordInput, db.ProjectRoleViewer)
	if err != nil {
		return nil, err
	}
	kind, rawID, _ := strings.Cut(string(in.ItemID), ":")
	id, _ := strconv.ParseInt(rawID, 10, 64)
	if kind == dto.TimelineChange {
		change, err := db.SLRecordChanges.GetByID(c.ctx, record.ID, id)
		if err != nil {
			return nil, err
		}
		return dto.ToRecordChange(change), nil
	}
	comment, err := db.SLRecordComments.GetByID(c.ctx, id)
	if err != nil {
		return nil, err
	}
	if comment.SLRecordID != record.ID {
		return nil, db.ErrSLRecordCommentNotFound
	}
	return collab.NewComment(record.UID, comment), nil
}

type mcpReferenceInput struct {
	Link string `json:"link" jsonschema:"The link, with its record and ref parameters"`
}

func (c *mcpCaller) getReference(in mcpReferenceInput) (interface{}, error) {
	references, err := resolveReferences(c.ctx, c.db, []string{in.Link})
	if err != nil {
		return nil, err
	}
	if len(references) == 0 {
		return nil, i18n.Errorf("record::reference_not_found")
	}
	return references[0], nil
}

type mcpReadEventsInput struct {
	mcpProjectInput
	After       string   `json:"after,omitempty" jsonschema:"next of the previous read, or the cursor of an event"`
	Types       []string `json:"types,omitempty" jsonschema:"Event types such as record.created, or record.* and comment.*, all if absent"`
	Tables      []string `json:"tables,omitempty" jsonschema:"UIDs of the tables, all if absent"`
	Mine        bool     `json:"mine,omitempty" jsonschema:"Only what is addressed to you or about the tasks you work on, only for bots"`
	ExcludeSelf bool     `json:"excludeSelf,omitempty" jsonschema:"Leave out what you did yourself"`
	Limit       mcpLimit `json:"limit,omitempty" jsonschema:"Number of events, 20 by default"`
}

func (c *mcpCaller) readEvents(in mcpReadEventsInput) (interface{}, error) {
	project, err := c.project(in.ProjectUID, db.ProjectRoleViewer)
	if err != nil {
		return nil, err
	}
	q := eventstream.Query{FromHead: in.After == "", Limit: in.Limit.value()}
	if !q.FromHead {
		if q.After, err = eventstream.DecodeCursor(project.ID, in.After); err != nil {
			return nil, err
		}
	}
	if q.Types, err = eventstream.ParseTypes(strings.Join(in.Types, ",")); err != nil {
		return nil, err
	}
	if q.TableIDs, err = eventTableIDs(c.ctx, project, in.Tables); err != nil {
		return nil, err
	}
	if in.Mine {
		if !c.user.IsBot() {
			return nil, i18n.Errorf("events::not_an_agent")
		}
		q.BotID = c.user.ID
	}
	if in.ExcludeSelf {
		q.ExcludeUserID = c.user.ID
	}
	page, err := eventstream.Read(c.ctx, db.ProjectEvents, project.ID, q)
	if err != nil {
		if errors.Is(err, eventstream.ErrCursorExpired) {
			// The positions to continue from, the REST API responds them as data.
			return nil, errors.Wrapf(err, "current: %s, earliest: %s",
				eventstream.EncodeCursor(project.ID, page.Stream.LastSeq), eventstream.EncodeCursor(project.ID, page.Stream.PrunedSeq))
		}
		return nil, err
	}
	renderer := &eventstream.Renderer{DB: c.db, Project: project, Tr: c.tr}
	events, err := renderer.Render(c.ctx, page.Events)
	if err != nil {
		return nil, errors.Wrap(err, "render events")
	}
	return dto.EventsResp{
		Events:  events,
		Next:    eventstream.EncodeCursor(project.ID, page.Next),
		HasMore: page.HasMore,
	}, nil
}

type mcpEventInput struct {
	mcpProjectInput
	EventID string `json:"eventId" jsonschema:"ID of the event, evt_ and so on"`
}

func (c *mcpCaller) getEvent(in mcpEventInput) (interface{}, error) {
	project, err := c.project(in.ProjectUID, db.ProjectRoleViewer)
	if err != nil {
		return nil, err
	}
	seq, ok := eventstream.ParseEventID(project.UID, in.EventID)
	if !ok {
		return nil, db.ErrProjectEventNotFound
	}
	event, err := db.ProjectEvents.Get(c.ctx, project.ID, seq)
	if err != nil {
		return nil, err
	}
	renderer := &eventstream.Renderer{DB: c.db, Project: project, Tr: c.tr, Full: true}
	events, err := renderer.Render(c.ctx, []*db.ProjectEvent{event})
	if err != nil {
		return nil, errors.Wrap(err, "render event")
	}
	return events[0], nil
}

type mcpCreateRecordInput struct {
	mcpTableInput
	Data map[string]interface{} `json:"data" jsonschema:"Values by field UID: text is a string, long_text a Markdown string, number a number (0.5 is 50%), checkbox a boolean, datetime an RFC 3339 string, single_select an option UID, multi_select an array of option UIDs, member an array of user IDs, url an object {\"url\": \"https://…\", \"title\": \"optional\"} or just the address, relation an array of record UIDs of linkedTableUID, attachment an array of attachments already in the project"`
	mcpWriteKey
}

func (c *mcpCaller) createRecord(in mcpCreateRecordInput) (mcpWrite, error) {
	project, table, err := c.table(in.mcpTableInput, db.ProjectRoleEditor)
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context) (interface{}, error) {
		return c.writeRecord(ctx, project, table, func(b *collab.Batch) (*db.SLRecord, error) {
			return b.CreateRecordWithDefaults(table, in.Data)
		})
	}, nil
}

type mcpUpdateRecordInput struct {
	mcpRecordInput
	Data map[string]interface{} `json:"data" jsonschema:"The values to change by field UID, in the same format as create_record. null clears a field"`
	mcpWriteKey
}

func (c *mcpCaller) updateRecord(in mcpUpdateRecordInput) (mcpWrite, error) {
	project, table, record, err := c.record(in.mcpRecordInput, db.ProjectRoleEditor)
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context) (interface{}, error) {
		return c.writeRecord(ctx, project, table, func(b *collab.Batch) (*db.SLRecord, error) {
			return patchRecord(b, table, record.UID, in.Data)
		})
	}, nil
}

// writeRecord writes a record as the user by a batch, the same way as the workflow steps, and returns its summary.
func (c *mcpCaller) writeRecord(ctx context.Context, project *db.Project, table *db.SLTable, write func(b *collab.Batch) (*db.SLRecord, error)) (interface{}, error) {
	var summary mcpRecord
	options := collab.BatchOptions{Origin: collab.Origin{UserID: c.user.ID}}
	err := c.hub.Batch(ctx, project, []*db.SLTable{table}, options, func(b *collab.Batch) error {
		record, err := write(b)
		if err != nil {
			return err
		}
		fields, err := b.Fields(table)
		if err != nil {
			return err
		}
		summary = c.summarizeRecord(table, fields, record)
		return nil
	})
	return summary, err
}

type mcpAddCommentInput struct {
	mcpRecordInput
	Body      string `json:"body" jsonschema:"Markdown text of at most 10000 characters. Mention a member as <@ID>"`
	ReplyToID int64  `json:"replyToId,omitempty" jsonschema:"ID of the comment to reply to, the number after comment: in the timeline"`
	mcpWriteKey
}

// mcpComment is a comment whose body is cut like the summaries of the timeline.
type mcpComment struct {
	*collab.Comment
	Truncated bool `json:"truncated,omitempty"`
}

func (c *mcpCaller) addComment(in mcpAddCommentInput) (mcpWrite, error) {
	project, table, record, err := c.record(in.mcpRecordInput, db.ProjectRoleViewer)
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context) (interface{}, error) {
		comment, err := c.hub.CreateComment(ctx, project, table, record, collab.Origin{UserID: c.user.ID}, collab.CommentOptions{
			Body:      in.Body,
			ReplyToID: in.ReplyToID,
		})
		if err != nil {
			return nil, err
		}
		return newMCPComment(comment), nil
	}, nil
}

func newMCPComment(comment *collab.Comment) mcpComment {
	summary := mcpComment{Comment: comment}
	summary.Body, summary.Truncated = eventstream.TruncateText(comment.Body, eventstream.SummaryLength)
	return summary
}

type mcpWriteReportInput struct {
	mcpRecordInput
	Status  db.ReportStatus `json:"status" jsonschema:"progress: you go on working. waiting: nothing to do until something else happens, such as a CI run. ready: the result is ready for a person to review. blocked or failed: you can not go on without a person. ended: the task is over"`
	Body    string          `json:"body" jsonschema:"What is done, or what you need from a person: Markdown text of at most 10000 characters, but the shorter the better. Mention a member as <@ID>"`
	Outcome db.TaskOutcome  `json:"outcome,omitempty" jsonschema:"How the task ended, only with the status ended: completed by default, merged or closed for its pull request, stopped by a person, or dropped if there was nothing to do"`
	URL     string          `json:"url,omitempty" jsonschema:"Web address of the details, such as a pull request"`
	mcpWriteKey
}

func (c *mcpCaller) writeReport(in mcpWriteReportInput) (mcpWrite, error) {
	project, table, record, err := c.record(in.mcpRecordInput, db.ProjectRoleEditor)
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context) (interface{}, error) {
		report := db.CommentReport{Status: in.Status, Outcome: in.Outcome, URL: in.URL}
		comment, err := c.hub.CreateReport(ctx, project, table, record, collab.Origin{UserID: c.user.ID}, in.Body, report)
		if err != nil {
			return nil, err
		}
		return newMCPComment(comment), nil
	}, nil
}

type mcpAskQuestionInput struct {
	mcpRecordInput
	Question     string              `json:"question" jsonschema:"The question in Markdown, with what one needs to know to decide"`
	Options      []mcpQuestionOption `json:"options" jsonschema:"2 to 5 answers to choose from"`
	Multiple     bool                `json:"multiple,omitempty" jsonschema:"Allow more than one option"`
	AllowText    bool                `json:"allowText,omitempty" jsonschema:"Allow a text besides the options"`
	AskedUserIDs []int64             `json:"askedUserIds,omitempty" jsonschema:"IDs of the members who can answer, anyone in the project if absent"`
	Deadline     string              `json:"deadline,omitempty" jsonschema:"When you need the answer, an RFC 3339 time. It is only shown to the people"`
	mcpWriteKey
}

type mcpQuestionOption struct {
	ID          string `json:"id,omitempty" jsonschema:"Unique in the question, the position from 1 if absent"`
	Title       string `json:"title" jsonschema:"Text of the button, at most 100 characters"`
	Description string `json:"description,omitempty" jsonschema:"What choosing it means"`
}

func (c *mcpCaller) askQuestion(in mcpAskQuestionInput) (mcpWrite, error) {
	project, table, record, err := c.record(in.mcpRecordInput, db.ProjectRoleEditor)
	if err != nil {
		return nil, err
	}
	question := db.AttentionInput{
		Options:      lo.Map(in.Options, func(o mcpQuestionOption, _ int) db.AttentionOption { return db.AttentionOption(o) }),
		Multiple:     in.Multiple,
		AllowText:    in.AllowText,
		AskedUserIDs: in.AskedUserIDs,
	}
	if in.Deadline != "" {
		deadline, err := time.Parse(time.RFC3339, in.Deadline)
		if err != nil {
			return nil, errors.Wrapf(db.ErrInvalidAttention, "deadline %q is not an RFC 3339 time", in.Deadline)
		}
		question.Deadline = &deadline
	}
	return func(ctx context.Context) (interface{}, error) {
		comment, err := c.hub.Ask(ctx, project, table, record, collab.Origin{UserID: c.user.ID}, in.Question, question)
		if err != nil {
			return nil, err
		}
		return newMCPComment(comment), nil
	}, nil
}

type mcpCloseQuestionInput struct {
	mcpRecordInput
	QuestionID int64 `json:"questionId" jsonschema:"ID of the question, the number after comment: in the timeline"`
	AnswerID   int64 `json:"answerId,omitempty" jsonschema:"ID of the reply with the answer, leave it out to withdraw the question"`
	mcpWriteKey
}

func (c *mcpCaller) closeQuestion(in mcpCloseQuestionInput) (mcpWrite, error) {
	project, table, record, err := c.record(in.mcpRecordInput, db.ProjectRoleViewer)
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context) (interface{}, error) {
		comment, err := c.hub.CloseAttention(ctx, project, table, record, collab.Origin{UserID: c.user.ID}, in.QuestionID, in.AnswerID)
		if err != nil {
			return nil, err
		}
		return newMCPComment(comment), nil
	}, nil
}

// mcpCredential is a credential which the bot can use.
type mcpCredential struct {
	// UID identifies the credential when sending a request.
	UID string `json:"uid"`
	// Name is the display name of the credential.
	Name string `json:"name"`
	// Hosts include their subdomains.
	Hosts []string `json:"hosts"`
	// Methods are the HTTP methods permitted for this credential.
	Methods []string `json:"methods"`
}

type mcpCredentials struct {
	Credentials []mcpCredential `json:"credentials"`
}

func (c *mcpCaller) listCredentials(in mcpProjectInput) (interface{}, error) {
	project, err := c.project(in.ProjectUID, db.ProjectRoleEditor)
	if err != nil {
		return nil, err
	}
	list, err := db.Credentials.List(c.ctx, project.ID, workflow.CredentialTypeHTTP)
	if err != nil {
		return nil, errors.Wrap(err, "list credentials")
	}
	out := mcpCredentials{Credentials: []mcpCredential{}}
	for _, item := range list {
		var config workflow.HTTPCredential
		if err := json.Unmarshal(item.Data, &config); err == nil && lo.Contains(config.Bots, c.user.ID) {
			out.Credentials = append(out.Credentials, mcpCredential{UID: item.UID, Name: item.Name, Hosts: config.HostList(), Methods: config.Methods})
		}
	}
	return out, nil
}

// maxMCPResponse is the size of the response body given to the model, the REST API returns more.
const maxMCPResponse = 32 << 10

type mcpSendRequestInput struct {
	mcpRecordInput
	CredentialUID string            `json:"credentialUID" jsonschema:"UID of the credential, from list_credentials"`
	Method        string            `json:"method,omitempty" jsonschema:"GET by default"`
	URL           string            `json:"url" jsonschema:"The complete address"`
	Headers       map[string]string `json:"headers,omitempty" jsonschema:"Headers besides the credential, such as Accept"`
	Body          string            `json:"body,omitempty" jsonschema:"Text of the request, such as JSON"`
	mcpWriteKey
}

func (c *mcpCaller) sendHTTPRequest(in mcpSendRequestInput) (mcpWrite, error) {
	project, table, record, err := c.record(in.mcpRecordInput, db.ProjectRoleEditor)
	if err != nil {
		return nil, err
	}
	credential, err := db.Credentials.GetByUID(c.ctx, in.CredentialUID)
	if errors.Is(err, db.ErrCredentialNotFound) || (err == nil && credential.ProjectID != project.ID) {
		return nil, i18n.Errorf("credential::not_found")
	} else if err != nil {
		return nil, errors.Wrap(err, "get credential")
	}
	send, err := prepareCredentialRequest(c.ctx, c.user, project, credentialTask{table, record}, credential, workflow.ProxyRequest{Method: in.Method, URL: in.URL, Headers: in.Headers, Body: in.Body})
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context) (interface{}, error) {
		response, err := send(ctx)
		if err != nil {
			return nil, err
		}
		response.Cut(maxMCPResponse)
		return response, nil
	}, nil
}
