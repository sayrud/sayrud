package workflow

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wuhan005/sayrud/internal/db"
	"github.com/wuhan005/sayrud/internal/i18n"
)

// loopbackSettings allow the requests to the test servers.
type loopbackSettings struct {
	db.SettingsStore
	networks []string
}

func (s loopbackSettings) GetSystem(context.Context) (*db.SystemSettings, error) {
	return &db.SystemSettings{NetworkAllowlist: s.networks}, nil
}

const proxySecret = `s3cr3t/"&+<token>??>>1`

func newProxyCredential(change ...func(c *HTTPCredential)) *HTTPCredential {
	c := &HTTPCredential{Auth: "bearer", Token: proxySecret, Hosts: "127.0.0.1\nexample.com", Methods: []string{"GET", "POST"}, Scheme: "any"}
	for _, fn := range change {
		fn(c)
	}
	return c
}

func localProxy() *Proxy {
	return &Proxy{Settings: loopbackSettings{networks: []string{"127.0.0.1"}}}
}

func messageKey(err error) string {
	localized, _ := err.(*i18n.Error)
	if localized == nil {
		return fmt.Sprint(err)
	}
	return localized.Key
}

func TestProxyLimits(t *testing.T) {
	for name, tc := range map[string]struct {
		in     ProxyRequest
		change func(c *HTTPCredential)
		key    string
	}{
		"allowed":               {in: ProxyRequest{URL: "https://example.com/a"}},
		"subdomain":             {in: ProxyRequest{URL: "https://api.Example.com:8443/a?b=c"}},
		"method in lowercase":   {in: ProxyRequest{Method: "post", URL: "https://example.com", Body: "{}"}},
		"another host":          {in: ProxyRequest{URL: "https://example.com.evil.net"}, key: "credential::host_not_allowed"},
		"a host with the name":  {in: ProxyRequest{URL: "https://evilexample.com"}, key: "credential::host_not_allowed"},
		"host in the user part": {in: ProxyRequest{URL: "https://example.com@evil.net/"}, key: "credential::invalid_url"},
		"host after backslash":  {in: ProxyRequest{URL: `https://evil.net\@example.com/`}, key: "credential::invalid_url"},
		"password in the URL":   {in: ProxyRequest{URL: "https://a:b@example.com"}, key: "credential::invalid_url"},
		"another scheme":        {in: ProxyRequest{URL: "ftp://example.com"}, key: "credential::invalid_url"},
		"no scheme":             {in: ProxyRequest{URL: "example.com"}, key: "credential::invalid_url"},
		"http":                  {in: ProxyRequest{URL: "http://example.com"}, change: func(c *HTTPCredential) { c.Scheme = "https" }, key: "credential::https_only"},
		"another method":        {in: ProxyRequest{Method: "DELETE", URL: "https://example.com"}, key: "credential::method_not_allowed"},
		"no hosts":              {in: ProxyRequest{URL: "https://example.com"}, change: func(c *HTTPCredential) { c.Hosts = "" }, key: "credential::host_not_allowed"},
		"large body":            {in: ProxyRequest{Method: "POST", URL: "https://example.com", Body: strings.Repeat("x", maxProxyRequest+1)}, key: "credential::body_too_large"},
		"own authorization":     {in: ProxyRequest{URL: "https://example.com", Headers: map[string]string{"authorization": "Bearer mine"}}, key: "credential::header_not_allowed"},
		"host header":           {in: ProxyRequest{URL: "https://example.com", Headers: map[string]string{"host": "evil.net"}}, key: "credential::header_not_allowed"},
		"compressed":            {in: ProxyRequest{URL: "https://example.com", Headers: map[string]string{"Accept-Encoding": "br"}}, key: "credential::header_not_allowed"},
		"header injection":      {in: ProxyRequest{URL: "https://example.com", Headers: map[string]string{"X-A": "a\r\nX-B: b"}}, key: "credential::header_not_allowed"},
		"bad header name":       {in: ProxyRequest{URL: "https://example.com", Headers: map[string]string{"X A": "a"}}, key: "credential::header_not_allowed"},
		"the injected header": {
			in: ProxyRequest{URL: "https://example.com", Headers: map[string]string{"x-api-KEY": "mine"}}, change: func(c *HTTPCredential) { c.Auth, c.Header, c.Value = "header", "X-Api-Key", "v" }, key: "credential::header_not_allowed",
		},
	} {
		c := newProxyCredential()
		if tc.change != nil {
			tc.change(c)
		}
		req, err := localProxy().Prepare(context.Background(), c, tc.in)
		if tc.key != "" {
			assert.Equal(t, tc.key, messageKey(err), name)
			continue
		}
		require.NoError(t, err, name)
		assert.Equal(t, "Bearer "+proxySecret, req.Header.Get("Authorization"), name)
	}
}

func TestProxySend(t *testing.T) {
	var got *http.Request
	var body []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r
		body, _ = io.ReadAll(r.Body)
		w.Header().Set("X-Reply", "yes")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":1}`))
	}))
	t.Cleanup(server.Close)
	send := func(c *HTTPCredential, in ProxyRequest) *ProxyResponse {
		t.Helper()
		in.URL = server.URL + in.URL
		req, err := localProxy().Prepare(context.Background(), c, in)
		require.NoError(t, err)
		return localProxy().Send(c, req)
	}

	response := send(newProxyCredential(), ProxyRequest{Method: "POST", URL: "/issues?page=2#top", Headers: map[string]string{"accept": "application/json"}, Body: `{"title":"x"}`})
	assert.Equal(t, http.StatusCreated, response.Status)
	assert.Equal(t, `{"id":1}`, response.Body)
	assert.Equal(t, "yes", response.Headers["x-reply"])
	assert.Equal(t, []string{"POST", "/issues?page=2", "Bearer " + proxySecret, "application/json", "application/json", `{"title":"x"}`},
		[]string{got.Method, got.RequestURI, got.Header.Get("Authorization"), got.Header.Get("Accept"), got.Header.Get("Content-Type"), string(body)})
	send(newProxyCredential(func(c *HTTPCredential) { c.Auth, c.Username, c.Password = "basic", "ann", "pass" }), ProxyRequest{Method: "POST", Body: "plain"})
	username, password, _ := got.BasicAuth()
	assert.Equal(t, []string{"ann", "pass", "text/plain; charset=utf-8"}, []string{username, password, got.Header.Get("Content-Type")})
	send(newProxyCredential(func(c *HTTPCredential) { c.Auth, c.Header, c.Value = "header", "X-API-Key", "k" }), ProxyRequest{Headers: map[string]string{"User-Agent": "agent"}})
	assert.Equal(t, []string{"k", "", "agent"}, []string{got.Header.Get("X-API-Key"), got.Header.Get("Authorization"), got.Header.Get("User-Agent")})
}

func TestProxyHidesCredential(t *testing.T) {
	quoted, _ := json.Marshal(proxySecret)
	pair := base64.StdEncoding.EncodeToString([]byte("ann:" + proxySecret))
	echoes := map[string]string{
		"plain": proxySecret, "json": string(quoted), "json with escaped slashes": strings.ReplaceAll(string(quoted), "/", `\/`), "html": html.EscapeString(proxySecret),
		"query": url.QueryEscape(proxySecret), "path": url.PathEscape(proxySecret), "base64": base64.StdEncoding.EncodeToString([]byte(proxySecret)),
		"base64url": base64.RawURLEncoding.EncodeToString([]byte(proxySecret)), "basic": "Basic " + pair,
	}
	var reply func(w http.ResponseWriter)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { reply(w) }))
	t.Cleanup(server.Close)
	basic := newProxyCredential(func(c *HTTPCredential) { c.Auth, c.Username, c.Password = "basic", "ann", proxySecret })
	send := func(c *HTTPCredential) *ProxyResponse {
		t.Helper()
		req, err := localProxy().Prepare(context.Background(), c, ProxyRequest{URL: server.URL})
		require.NoError(t, err)
		return localProxy().Send(c, req)
	}
	for name, echo := range echoes {
		reply = func(w http.ResponseWriter) {
			w.Header().Set("X-Echo", echo)
			w.Header().Set("Set-Cookie", "session=1")
			_, _ = fmt.Fprintf(w, "you sent [%s] and [%s]", echo, echo)
		}
		response := send(basic)
		assert.NotContains(t, response.Body+response.Headers["x-echo"], echo, name)
		assert.Equal(t, 2, strings.Count(response.Body, redacted), name)
		assert.NotContains(t, response.Headers, "set-cookie", "a session is a credential, too")
		if name != "basic" {
			assert.Contains(t, send(newProxyCredential()).Body, "["+strings.ReplaceAll(echo, strings.Trim(echo, `"`), redacted)+"]", name)
		}
	}

	// A body which is cut off in the middle of the credential does not end with its first half.
	reply = func(w http.ResponseWriter) {
		_, _ = w.Write(append(bytes.Repeat([]byte("x"), maxProxyResponse-5), proxySecret...))
	}
	response := send(newProxyCredential())
	assert.True(t, response.Truncated)
	assert.Equal(t, strings.Repeat("x", maxProxyResponse-5), response.Body)
	reply = func(w http.ResponseWriter) { _, _ = w.Write(bytes.Repeat([]byte("€"), maxProxyResponse)) }
	response = send(newProxyCredential())
	assert.Equal(t, maxProxyResponse/3, strings.Count(response.Body, "€"), "a character which is cut off is dropped")
	response.Cut(5)
	assert.Equal(t, "€", response.Body)

	reply = func(w http.ResponseWriter) { _, _ = w.Write([]byte{0x89, 'P', 'N', 'G', 0, 0xff}) }
	response = send(newProxyCredential())
	assert.True(t, response.Binary)
	assert.Empty(t, response.Body)
	reply = func(w http.ResponseWriter) { _, _ = w.Write([]byte("short")) }
	response = send(newProxyCredential())
	response.Cut(5)
	assert.Equal(t, &ProxyResponse{Status: 200, Body: "short", Headers: response.Headers}, response)
}

func TestProxyStaysAtTheHost(t *testing.T) {
	reached := false
	elsewhere := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached = true }))
	t.Cleanup(elsewhere.Close)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, elsewhere.URL, http.StatusTemporaryRedirect)
	}))
	t.Cleanup(server.Close)
	c := newProxyCredential(func(c *HTTPCredential) { c.Auth, c.Header, c.Value = "header", "X-API-Key", "k" })
	req, err := localProxy().Prepare(context.Background(), c, ProxyRequest{URL: server.URL})
	require.NoError(t, err)
	response := localProxy().Send(c, req)
	assert.Equal(t, http.StatusTemporaryRedirect, response.Status)
	assert.Equal(t, elsewhere.URL, response.Headers["location"], "the agent decides whether to go there")
	assert.False(t, reached)

	// The hosts can be names of private addresses.
	private := (&Proxy{Settings: loopbackSettings{}}).Send(c, req)
	assert.Zero(t, private.Status)
	assert.Contains(t, private.Error, "not public")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	assert.NotEmpty(t, localProxy().Send(c, req.WithContext(ctx)).Error)

	// What is lost after the headers is told along with what came.
	broken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "100")
		_, _ = w.Write([]byte("partial " + proxySecret[:6]))
	}))
	t.Cleanup(broken.Close)
	bearer := newProxyCredential()
	req, err = localProxy().Prepare(context.Background(), bearer, ProxyRequest{URL: broken.URL})
	require.NoError(t, err)
	response = localProxy().Send(bearer, req)
	assert.Equal(t, []interface{}{200, "partial ", true}, []interface{}{response.Status, response.Body, response.Truncated})
	assert.NotEmpty(t, response.Error)
}

func TestPrepareHTTPCredential(t *testing.T) {
	def := CredentialType(CredentialTypeHTTP)
	require.NotNil(t, def)
	input := func(change func(in *CredentialInput)) CredentialInput {
		in := CredentialInput{Data: map[string]interface{}{"auth": "bearer", "hosts": "api.github.com", "methods": []interface{}{"GET"}, "scheme": "https"}, Secrets: map[string]string{"token": " abc\n"}}
		if change != nil {
			change(&in)
		}
		return in
	}
	hosts := func(n int) string {
		return strings.Join(lo.Times(n, func(i int) string { return fmt.Sprintf("h%d.example.com", i) }), "\n")
	}
	data, secrets, err := PrepareCredential(def, input(func(in *CredentialInput) {
		in.Data["hosts"] = "https://API.github.com/user, uploads.github.com\n*.example.com api.github.com"
		in.Data["methods"] = []interface{}{"POST", "GET"}
		in.Data["bots"] = []interface{}{4.0, 4.0, -1.0, "x", 5.0}
	}), nil)
	require.NoError(t, err)
	assert.Equal(t, map[string]interface{}{
		"auth": "bearer", "hosts": "api.github.com\nexample.com\nuploads.github.com", "methods": []interface{}{"GET", "POST"}, "scheme": "https", "bots": []interface{}{4.0, 5.0},
	}, data)
	assert.Equal(t, map[string]string{"token": "abc"}, secrets)

	for name, tc := range map[string]struct {
		change func(in *CredentialInput)
		key    string
	}{
		"any host":            {func(in *CredentialInput) { in.Data["hosts"] = "api.github.com *" }, "credential::invalid_host"},
		"not a host":          {func(in *CredentialInput) { in.Data["hosts"] = "api_github" }, "credential::invalid_host"},
		"no host":             {func(in *CredentialInput) { in.Data["hosts"] = " " }, "credential::field_required"},
		"no method":           {func(in *CredentialInput) { in.Data["methods"] = []interface{}{} }, "credential::field_required"},
		"an unknown method":   {func(in *CredentialInput) { in.Data["methods"] = []interface{}{"GET", "TRACE"} }, "credential::invalid_field"},
		"a secret with lines": {func(in *CredentialInput) { in.Secrets["token"] = "a\nb" }, "credential::invalid_field"},
		"a forbidden header": {func(in *CredentialInput) {
			in.Data["auth"], in.Data["header"], in.Secrets["value"] = "header", "host", "v"
		}, "credential::invalid_field"},
		"no secret":    {func(in *CredentialInput) { in.Secrets = nil }, "credential::field_required"},
		"blank secret": {func(in *CredentialInput) { in.Secrets["token"] = " \n" }, "credential::field_required"},
		"blank password": {func(in *CredentialInput) {
			in.Data["auth"], in.Data["username"], in.Secrets["password"] = "basic", "ann", "  "
		}, "credential::field_required"},
		"too many hosts": {func(in *CredentialInput) { in.Data["hosts"] = hosts(51) }, "credential::too_many_hosts"},
	} {
		_, _, err := PrepareCredential(def, input(tc.change), nil)
		assert.Equal(t, tc.key, messageKey(err), name)
	}

	data, _, err = PrepareCredential(def, input(func(in *CredentialInput) { in.Data["hosts"] = hosts(50) + " " + hosts(50) }), nil)
	require.NoError(t, err, "the same hosts count once")
	assert.Len(t, strings.Fields(Text(data["hosts"])), 50)
	for _, header := range []string{"authorization", "Authorization", "AUTHORIZATION"} {
		_, _, err := PrepareCredential(def, input(func(in *CredentialInput) {
			in.Data["auth"], in.Data["header"], in.Secrets["value"] = "header", header, "token abc"
		}), nil)
		assert.NoError(t, err, header)
	}

	// Whoever adds a host must know the secret.
	saved := []byte(`{"hosts":"github.com"}`)
	edit := func(hosts, token string) error {
		_, secrets, err := PrepareCredential(def, input(func(in *CredentialInput) {
			in.CurrentData, in.Data["hosts"], in.Secrets = saved, hosts, map[string]string{"token": token, "value": lo.Ternary(token == "?", "x", "")}
			in.Secrets["token"] = strings.Trim(token, "?")
		}), map[string]string{"token": "saved"})
		if err == nil && token == "" {
			assert.Equal(t, "saved", secrets["token"])
		}
		return err
	}
	assert.NoError(t, edit("api.github.com", ""), "fewer hosts")
	assert.Equal(t, "credential::hosts_need_secret", messageKey(edit("github.com evil.net", "")))
	assert.Equal(t, "credential::hosts_need_secret", messageKey(edit("github.com evil.net", "  ")), "spaces are no secret")
	assert.Equal(t, "credential::hosts_need_secret", messageKey(edit("com", "")))
	assert.NoError(t, edit("github.com evil.net", "new"))
	assert.Equal(t, "credential::field_required", messageKey(edit("github.com evil.net", "?")), "another secret does not stand in for it")
}

func TestHTTPCredentialTest(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer good" {
			w.WriteHeader(http.StatusUnauthorized)
		}
	}))
	t.Cleanup(server.Close)
	previous := db.Settings
	db.Settings = loopbackSettings{networks: []string{"127.0.0.1"}}
	t.Cleanup(func() { db.Settings = previous })
	try := func(token, url string) error {
		values := map[string]interface{}{"auth": "bearer", "token": token, "hosts": "127.0.0.1", "methods": []interface{}{"POST"}, "scheme": "any"}
		return TestCredential(context.Background(), CredentialType(CredentialTypeHTTP), values, map[string]string{"url": url}, CredentialTestMessage{})
	}
	assert.NoError(t, try("good", server.URL), "also if only other methods are allowed")
	assert.EqualError(t, try("bad", server.URL), "the server responded 401")
	assert.Equal(t, "credential::host_not_allowed", messageKey(try("good", "https://example.com")))
	assert.Error(t, try("good", "http://127.0.0.1:1"))
}

func TestCredentialUses(t *testing.T) {
	gormDB := newTestDB(t)
	ctx := context.Background()
	store := db.NewCredentialUsesStore(gormDB)
	for i := 0; i < 3; i++ {
		require.NoError(t, store.Create(ctx, &db.CredentialUse{CredentialID: 7, UserID: 4, TableUID: "tbl", RecordUID: "rec", Method: "GET", URL: fmt.Sprintf("https://example.com/%d", i)}))
	}
	require.NoError(t, store.Create(ctx, &db.CredentialUse{CredentialID: 8, UserID: 4, TableUID: "tbl", RecordUID: "rec", Method: "GET", URL: "https://example.com"}))
	uses, err := store.List(ctx, 7, 0, 2)
	require.NoError(t, err)
	require.Len(t, uses, 2)
	assert.Equal(t, "https://example.com/2", uses[0].URL)
	assert.Nil(t, uses[0].FinishedAt)
	require.NoError(t, store.Finish(ctx, uses[0].ID, 201, "cut off", 1500*time.Millisecond))
	rest, err := store.List(ctx, 7, uses[1].ID, 2)
	require.NoError(t, err)
	require.Len(t, rest, 1)
	uses, err = store.List(ctx, 7, 0, 1)
	require.NoError(t, err)
	assert.Equal(t, []interface{}{201, "cut off", int64(1500)}, []interface{}{uses[0].Status, uses[0].Error, uses[0].DurationMs})
	assert.NotNil(t, uses[0].FinishedAt)

	require.NoError(t, gormDB.Model(&db.CredentialUse{}).Where("id = ?", rest[0].ID).Update("created_at", time.Now().Add(-credentialUseRetention-time.Hour)).Error)
	deleted, err := store.DeleteBefore(ctx, time.Now().Add(-credentialUseRetention))
	require.NoError(t, err)
	assert.Equal(t, int64(1), deleted)
}
