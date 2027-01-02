package dto

import "github.com/wuhan005/sayrud/internal/db"

type LinkShare struct {
	// Enabled reports whether the table is accessible through a share link.
	Enabled bool `json:"enabled"`
	// IncludeChildren reports whether the link also grants access to the other tables in the project.
	IncludeChildren bool `json:"includeChildren"`
	// PasswordEnabled reports whether visitors must enter a password to open the link.
	PasswordEnabled bool `json:"passwordEnabled"`
	// Password is returned only by sharing settings restricted to project managers.
	Password string `json:"password,omitempty"`
	// URL is the relative path to the shared table, empty when sharing is disabled.
	URL string `json:"url"`
} // @name LinkShare

func ToLinkShare(project *db.Project, table *db.SLTable) LinkShare {
	share := LinkShare{
		Enabled:         table.ShareEnabled,
		IncludeChildren: table.ShareIncludeChildren,
		PasswordEnabled: table.SharePasswordHash != "",
	}
	if table.ShareEnabled {
		share.URL = "/base/" + project.UID + "/" + table.UID
	}

	return share
}

type ResolvedLinkShare struct {
	Token string `json:"token"`
} // @name ResolvedLinkShare

type SharedProject struct {
	Project         *Project `json:"project"`
	Tables          []*Table `json:"tables"`
	TableUID        string   `json:"tableUID"`
	IncludeChildren bool     `json:"includeChildren"`
} // @name SharedProject
