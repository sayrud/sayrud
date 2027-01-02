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
