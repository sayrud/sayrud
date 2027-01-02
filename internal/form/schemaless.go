// Copyright 2023 E99p1ant. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

package form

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
	Type string `json:"type" valid:"required" enums:"text,single_select,multi_select,datetime,number,checkbox,member,attachment,formula,created_by,created_at,updated_by,updated_at"`
	// Metadata is the type-specific configuration, e.g. select options or the formula expression.
	Metadata map[string]interface{} `json:"metadata,omitempty"`
} // @name CreateField

// UpdateField only updates the non-null properties.
type UpdateField struct {
	// Label replaces the column heading when provided.
	Label *string `json:"label,omitempty"`
	// Type selects a new field type and requires matching metadata when changed.
	Type *string `json:"type,omitempty" enums:"text,single_select,multi_select,datetime,number,checkbox,member,attachment,formula,created_by,created_at,updated_by,updated_at"`
	// Metadata replaces the whole field configuration, it is required when the type changes.
	Metadata map[string]interface{} `json:"metadata,omitempty"`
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

type FetchRecords struct {
	UIDs []string `json:"uids"`
} // @name FetchRecords

// QueryRecords filters, groups and sorts the records. Multiple filters are combined with AND.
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
	// The member, created_by and updated_by fields take user IDs, and `@me` stands for the requester.
	Value string `json:"value"`
} // @name QueryRecordsFilter

type QueryRecordsSort struct {
	FieldUID string `json:"fieldUID"`
	Order    string `json:"order,omitempty" enums:"asc,desc"`
} // @name QueryRecordsSort

type QueryRecordsGroup struct {
	FieldUID string `json:"fieldUID"`
} // @name QueryRecordsGroup

type CreateRecordComment struct {
	// Body is the Markdown text of at most 10000 characters, a member of the project is mentioned as <@userID>.
	Body string `json:"body" valid:"required"`
	// ReplyToID is the comment of the record replied to, omitted for a root comment.
	ReplyToID int64 `json:"replyToId,omitempty"`
	// Kind must be comment if set, the other kinds are reserved.
	Kind string `json:"kind,omitempty" enums:"comment"`
} // @name CreateRecordComment

type UpdateRecordComment struct {
	// Body replaces the Markdown text, the mentions are parsed again.
	Body string `json:"body" valid:"required"`
} // @name UpdateRecordComment
