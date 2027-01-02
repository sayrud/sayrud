package route

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wuhan005/sayrud/internal/ai"
	"github.com/wuhan005/sayrud/internal/db"
	"github.com/wuhan005/sayrud/internal/sso"
)

// TestAdminAIKey saves and tests the settings of two servers, neither of which gets the key of the other.
func TestAdminAIKey(t *testing.T) {
	f := newTokenRoutesFixture(t)
	sso.SetKey([]byte("0123456789abcdef0123456789abcdef"))
	t.Cleanup(func() { sso.SetKey(nil) })
	require.NoError(t, f.db.Model(f.owner).Update("is_admin", true).Error)
	var received []string
	newServer := func(name string) string {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			received = append(received, name+" "+r.Header.Get("Authorization"))
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"OK"}}]}`))
		}))
		t.Cleanup(server.Close)
		return server.URL + "/v1"
	}
	first, second := newServer("first"), newServer("second")
	send := func(method, path, baseURL, more string) {
		t.Helper()
		response := f.send(false, method, "/_/admin/ai"+path, `{"enabled":true,"baseURL":"`+baseURL+`","model":"m","timeoutSeconds":5`+more+`}`)
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	}
	saved := func() string {
		t.Helper()
		settings, err := db.Settings.GetAI(context.Background())
		require.NoError(t, err)
		key, err := ai.OpenAPIKey(settings.SealedAPIKey)
		require.NoError(t, err)
		return key
	}

	send(http.MethodPut, "", first, `,"apiKey":"secret"`)
	send(http.MethodPost, "/test", first+"/", "")
	send(http.MethodPost, "/test", second, "")
	send(http.MethodPost, "/test", second, `,"apiKey":"other"`)
	send(http.MethodPost, "/test", first, `,"clearAPIKey":true`)
	assert.Equal(t, []string{"first Bearer secret", "second ", "second Bearer other", "first "}, received)

	send(http.MethodPut, "", first+"/", "")
	assert.Equal(t, "secret", saved(), "the address is the same")
	send(http.MethodPut, "", second, "")
	assert.Empty(t, saved())
}
