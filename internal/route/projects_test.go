package route

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wuhan005/sayrud/internal/db"
)

func TestListProjectsRole(t *testing.T) {
	ctx := context.Background()
	f := newTokenRoutesFixture(t)
	project := f.projects[0]
	viewer, err := db.Users.Create(ctx, db.CreateUserOptions{Email: "viewer@example.com", UserName: "viewer"})
	require.NoError(t, err)
	require.NoError(t, db.ProjectMembers.Set(ctx, project.ID, viewer.ID, db.ProjectRoleViewer))
	require.NoError(t, db.Users.SetAdmin(ctx, viewer.ID, true))
	viewerSession, err := db.UserSessions.Create(ctx, db.CreateUserSessionOptions{UserID: viewer.ID, TTL: time.Hour})
	require.NoError(t, err)
	bot := func(owner *db.User, role db.ProjectRole) string {
		user, err := db.Users.CreateBot(ctx, "bot", owner.ID)
		require.NoError(t, err)
		require.NoError(t, db.ProjectMembers.Set(ctx, project.ID, user.ID, role))
		_, token, err := db.AccessTokens.Create(ctx, db.CreateAccessTokenOptions{UserID: user.ID, Name: "bot", Scopes: []db.AccessTokenScope{db.AccessTokenScopeRead}})
		require.NoError(t, err)
		return token
	}

	for _, tc := range []struct {
		name, auth string
		want       db.ProjectRole
	}{
		{"owner", "session:" + f.session, db.ProjectRoleOwner},
		{"admin who is a viewer", "session:" + viewerSession, db.ProjectRoleViewer},
		{"bot of the owner", bot(f.owner, db.ProjectRoleManager), db.ProjectRoleManager},
		{"bot below its owner", bot(f.manager, db.ProjectRoleEditor), db.ProjectRoleEditor},
		{"bot above its owner", bot(viewer, db.ProjectRoleManager), db.ProjectRoleViewer},
	} {
		t.Run(tc.name, func(t *testing.T) {
			response := call(t, f.router, tc.auth, http.MethodGet, "/_/projects", "")
			require.Equal(t, http.StatusOK, response.Code, response.Body.String())
			var list struct {
				Data struct {
					Projects []struct{ UID, Role string }
				}
			}
			require.NoError(t, json.Unmarshal(response.Body.Bytes(), &list))
			require.NotEmpty(t, list.Data.Projects)
			assert.Equal(t, project.UID, list.Data.Projects[0].UID)
			assert.Equal(t, string(tc.want), list.Data.Projects[0].Role)
		})
	}
}
