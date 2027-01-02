// Copyright 2024 E99p1ant. All rights reserved.
// Use of this source code is governed by a MIT-style
// license that can be found in the LICENSE file.

package form

type CreateProject struct {
	Name string `json:"name" valid:"required"`
} // @name CreateProject

type UpdateProject struct {
	// Name replaces the project's display name when provided.
	Name *string `json:"name,omitempty"`

	// Icon is a lowercase kebab-case identifier, an empty string resets the icon.
	Icon *string `json:"icon,omitempty" maxLength:"64"`
	// Color is orange, coral, pink, purple, indigo, blue, teal or green; an empty string resets the color.
	Color *string `json:"color,omitempty"`
} // @name UpdateProject

type MoveProjectNavigation struct {
	// UID identifies the table or workflow to move in the project sidebar.
	UID string `json:"uid" maxLength:"64"`
	// TargetUID identifies the item to place the moved entry before or after.
	TargetUID string `json:"targetUID" maxLength:"64"`

	// After places the item after the target; otherwise it is placed before it.
	After bool `json:"after"`
} // @name MoveProjectNavigation

type AddProjectMember struct {
	Email string `json:"email" valid:"required"`
	Role  string `json:"role" valid:"required" enums:"manager,editor,viewer"`
} // @name AddProjectMember

// ResolveMembers lists the IDs referenced by the member and system fields, at most 1000 of each.
type ResolveMembers struct {
	UserIDs     []int64 `json:"userIDs"`
	WorkflowIDs []int64 `json:"workflowIDs"`
} // @name ResolveMembers

type TransferProjectOwner struct {
	UserID int64 `json:"userID" valid:"required"`
} // @name TransferProjectOwner

type UpdateProjectMember struct {
	Role string `json:"role" valid:"required" enums:"manager,editor,viewer"`
} // @name UpdateProjectMember

// SaveWebhook is the configuration of a webhook.
type SaveWebhook struct {
	// URL is the http or https address receiving the events.
	URL string `json:"url" valid:"required"`
	// Description is an optional note of at most 200 characters.
	Description string `json:"description"`
	// EventTypes are the event types delivered, empty for all; a prefix such as record.* is expanded.
	EventTypes []string `json:"eventTypes"`
	// TableUIDs are the tables delivered, empty for all.
	TableUIDs []string `json:"tableUIDs"`
	// Enabled pauses the webhook when false and resumes it from where it stopped when true, it is ignored when creating.
	Enabled *bool `json:"enabled,omitempty"`
} // @name SaveWebhook

// ResumeWebhook resumes the deliveries of a webhook.
type ResumeWebhook struct {
	// SkipBacklog drops the pending events and continues from the current position.
	SkipBacklog bool `json:"skipBacklog"`
} // @name ResumeWebhook
