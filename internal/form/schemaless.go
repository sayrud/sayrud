// Copyright 2023 E99p1ant. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

package form

import (
	"github.com/wuhan005/sayrud/internal/db"
)

type CreateTable struct {
	Name string `json:"name" valid:"required"`
} // @name CreateTable

type UpdateTable struct {
	Name *string `json:"name,omitempty"`
} // @name UpdateTable

type CreateFields struct {
	Fields []CreateField `json:"fields" valid:"required"`
} // @name CreateFields

type ResolveFieldOptions struct {
	FieldUID string                 `json:"fieldUID"`
	Type     string                 `json:"type"`
	Metadata map[string]interface{} `json:"metadata"`
	Data     map[string]interface{} `json:"data"`
} // @name ResolveFieldOptions

type CreateField struct {
	// Label is the column heading shown to users.
	Label string `json:"label" valid:"required"`
	// Type determines the field's value format and available configuration.
	Type string `json:"type" valid:"required" enums:"text,long_text,single_select,multi_select,datetime,number,checkbox,member,url,relation,attachment,formula,created_by,created_at,updated_by,updated_at"`
	// Metadata is the type-specific configuration, e.g. select options or the formula expression.
	// A relation field takes `{"tableUID": "...", "multiple": true, "twoWay": false}`, twoWay adds a field linking back to the linked table.
	Metadata map[string]interface{} `json:"metadata,omitempty"`
	// Writers restricts who can change the values, omitted for everyone who can edit the records.
	Writers []db.WriterKind `json:"writers,omitempty" swaggertype:"array,string" enums:"human,bot,workflow"`
	// Role is the part the field plays in a table of agent tasks, by which the reports of the agents find the fields to write. stage and outcome are
	// single_select, report is long_text, ended_at is datetime, and the others are member fields.
	Role db.FieldRole `json:"role,omitempty" swaggertype:"string" enums:"stage,outcome,report,ended_at,progress_at,stalled,agent,requester,watchers,mandate"`
} // @name CreateField

// UpdateField only updates the non-null properties.
type UpdateField struct {
	// Label replaces the column heading when provided.
	Label *string `json:"label,omitempty"`
	// Type selects a new field type and requires matching metadata when changed.
	Type *string `json:"type,omitempty" enums:"text,long_text,single_select,multi_select,datetime,number,checkbox,member,url,relation,attachment,formula,created_by,created_at,updated_by,updated_at"`
	// Metadata replaces the whole field configuration, it is required when the type changes.
	Metadata map[string]interface{} `json:"metadata,omitempty"`
	// Writers replaces the kinds of the writers who can change the values, all the kinds remove the restriction. It needs the manage permission, and bots can not change it.
	Writers []db.WriterKind `json:"writers,omitempty" swaggertype:"array,string" enums:"human,bot,workflow"`
} // @name UpdateField

type UpdateFieldPosition struct {
	// Position is the zero-based index the field moves to, it is clamped into the valid range.
	Position int64 `json:"position"`
} // @name UpdateFieldPosition

type CreateRecord struct {
	// Data is the cell values keyed by field UID.
	Data map[string]interface{} `json:"data,omitempty"`
} // @name CreateRecord

type BatchCreateRecords struct {
	// Data is the list of cell values keyed by field UID, one item for each record.
	Data []map[string]interface{} `json:"data" valid:"required"`
} // @name BatchCreateRecords

type UpdateRecord struct {
	// Data replaces all the cell values of the record, keyed by field UID.
	Data map[string]interface{} `json:"data"`
} // @name UpdateRecord

type PatchRecord struct {
	// Data are the cell values to change, keyed by field UID. The other fields keep their values, and null clears one.
	Data map[string]interface{} `json:"data"`
} // @name PatchRecord

type FetchRecords struct {
	UIDs []string `json:"uids"`
} // @name FetchRecords

// QueryRecords filters, groups and sorts the records. Multiple filters are combined with AND, and each with its alternatives with OR.
type QueryRecords struct {
	// Filter lists the conditions that each returned record must satisfy.
	Filter []QueryRecordsFilter `json:"filter,omitempty"`
	// Order lists sort keys in decreasing order of precedence.
	Order []QueryRecordsSort `json:"order,omitempty"`
	// Group sorts the records by the field values before Order, so records in the same group are adjacent.
	Group []QueryRecordsGroup `json:"group,omitempty"`
	// Limit defaults to 20 when it is not positive.
	Limit int `json:"limit,omitempty"`
	// Offset is the number of matching records to skip before returning results.
	Offset int `json:"offset,omitempty"`
} // @name QueryRecords

type QueryRecordsFilter struct {
	// FieldUID identifies the field whose value is tested.
	FieldUID string `json:"fieldUID"`
	// Operation selects the comparison to apply to the field and Value.
	Operation string `json:"operation" enums:"eq,neq,gt,lt,gte,lte,in,nin,like"`
	// Value is a JSON array (e.g. `["a","b"]`) for in / nin, and a single value for other operations.
	// The member, created_by and updated_by fields take user IDs, and `@me` stands for the requester. The relation fields take record UIDs.
	Value string `json:"value"`
	// Or are the alternatives, the condition is met if it or any of them is.
	Or []QueryRecordsFilter `json:"or,omitempty"`
} // @name QueryRecordsFilter

type QueryRecordsSort struct {
	FieldUID string `json:"fieldUID"`
	Order    string `json:"order,omitempty" enums:"asc,desc"`
} // @name QueryRecordsSort

type QueryRecordsGroup struct {
	FieldUID string `json:"fieldUID"`
} // @name QueryRecordsGroup

type CreateRecordComment struct {
	// Body is the Markdown text of at most 10000 characters, a member of the project is mentioned as <@userID>. It is not needed with answers.
	Body string `json:"body"`
	// ReplyToID is the comment of the record replied to, omitted for a root comment.
	ReplyToID int64 `json:"replyToId,omitempty"`
	// Kind is comment by default. The bots write a report with report, whose body tells what is done or needed, and ask a question with attention, whose body
	// is the question.
	Kind string `json:"kind,omitempty" enums:"comment,report,attention"`
	// Report is the status of the task, only for a report.
	Report *db.CommentReport `json:"report,omitempty"`
	// Attention is the options of the question, only for a question.
	Attention *db.AttentionInput `json:"attention,omitempty"`
	// Answers answers a pending question. The comment is a reply to it, whose body tells the options chosen and the text.
	Answers *db.CommentAnswers `json:"answers,omitempty"`
} // @name CreateRecordComment

type ResolveAttention struct {
	// AnswerID is the text reply answering the question, omitted to withdraw the question.
	AnswerID int64 `json:"answerId,omitempty"`
} // @name ResolveAttention

type UpdateRecordComment struct {
	// Body replaces the Markdown text, the mentions are parsed again.
	Body string `json:"body" valid:"required"`
} // @name UpdateRecordComment
