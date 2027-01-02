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
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/cockroachdb/errors"
	"github.com/samber/lo"

	"github.com/wuhan005/sayrud/internal/db"
	"github.com/wuhan005/sayrud/internal/i18n"
	"github.com/wuhan005/sayrud/internal/manifest"
)

// CredentialTypeHTTP is the type of the credentials which the agents send requests with.
const CredentialTypeHTTP = "http"

const (
	proxyTimeout    = 30 * time.Second
	maxProxyRequest = 1 << 20
	// maxProxyResponse is the size of the response body read.
	maxProxyResponse = 1 << 20
	// credentialUseRetention is how long the uses of the credentials are kept.
	credentialUseRetention = 180 * 24 * time.Hour
	// redacted replaces the credential wherever a response contains it.
	redacted = "***"
)

// HTTPCredential is a decrypted http credential. The agents using it do not see it: it is added to their requests and removed from the responses.
type HTTPCredential struct {
	// Auth selects bearer, custom header, or basic authentication.
	Auth string `json:"auth"`
	// Token is the secret sent with bearer authentication.
	Token string `json:"token"`
	// Header names the header used for custom authentication.
	Header string `json:"header"`
	// Value is the secret sent in the custom header.
	Value string `json:"value"`
	// Username is the account name for basic authentication.
	Username string `json:"username"`
	// Password is the account password for basic authentication.
	Password string `json:"password"`
	// Hosts are the hosts it is sent to including their subdomains, one on each line.
	Hosts string `json:"hosts"`
	// Methods are the HTTP methods permitted for this credential.
	Methods []string `json:"methods"`
	// Scheme is https, or any to allow http as well.
	Scheme string `json:"scheme"`
	// Bots are the bots allowed to use it, nobody if empty.
	Bots []int64 `json:"bots"`
}

// OpenHTTPCredential decrypts the credential, whose type must be http.
func OpenHTTPCredential(c *db.Credential) (*HTTPCredential, error) {
	secrets, err := OpenSecrets(c.Sealed)
	if err != nil {
		return nil, i18n.Errorf("credential::secret_key_required")
	}
	return decodeValues[HTTPCredential](CredentialValues(c.Data, secrets))
}

// HostList returns the allowed hosts.
func (c *HTTPCredential) HostList() []string {
	return strings.Fields(c.Hosts)
}

// injected returns the header with the credential.
func (c *HTTPCredential) injected() (string, string) {
	switch c.Auth {
	case "basic":
		return "Authorization", "Basic " + base64.StdEncoding.EncodeToString([]byte(c.Username+":"+c.Password))
	case "header":
		return c.Header, c.Value
	default:
		return "Authorization", "Bearer " + c.Token
	}
}

// ProxyRequest is a request of an agent to be sent with a credential.
type ProxyRequest struct {
	Method  string
	URL     string
	Headers map[string]string
	Body    string
}

// ProxyResponse is what an agent gets back, without the credential.
type ProxyResponse struct {
	// Status is the status code, 0 if there is no response.
	Status int `json:"status"`
	// Headers are the headers in lowercase, without the cookies.
	Headers map[string]string `json:"headers,omitempty"`
	// Body is the text of the response with credential values redacted.
	Body string `json:"body,omitempty"`
	// Truncated reports whether only part of the response body was returned.
	Truncated bool `json:"truncated,omitempty"`
	// Binary reports whether a non-text body was omitted.
	Binary bool `json:"binary,omitempty"`
	// Error is why there is no response or only a part of it. The server may have carried out the request.
	Error string `json:"error,omitempty"`
} // @name CredentialResponse

// Cut shortens the body to at most limit bytes.
func (r *ProxyResponse) Cut(limit int) {
	if len(r.Body) > limit {
		r.Body, r.Truncated = strings.ToValidUTF8(r.Body[:limit], ""), true
	}
}

// proxyHeaders are set by the proxy or the connection, or would let the agent send the credential to somewhere else or get it back in a form that is not recognized.
var proxyHeaders = []string{
	"Accept-Encoding", "Authorization", "Connection", "Content-Length", "Cookie", "Expect", "Host", "Keep-Alive", "Proxy-Authenticate", "Proxy-Authorization",
	"Proxy-Connection", "Te", "Trailer", "Transfer-Encoding", "Upgrade",
}

var headerNamePattern = regexp.MustCompile("^[A-Za-z0-9!#$%&'*+.^_`|~-]+$")

// check returns the request without the credential if it is within the limits, the errors are *i18n.Error.
func (c *HTTPCredential) check(ctx context.Context, in ProxyRequest) (*http.Request, error) {
	u, err := url.Parse(strings.TrimSpace(in.URL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return nil, i18n.Errorf("credential::invalid_url")
	}
	method := strings.ToUpper(lo.CoalesceOrEmpty(strings.TrimSpace(in.Method), http.MethodGet))
	switch {
	case !manifest.HostAllowed(u.Hostname(), c.HostList()):
		return nil, i18n.Errorf("credential::host_not_allowed", u.Hostname())
	case u.Scheme != "https" && c.Scheme != "any":
		return nil, i18n.Errorf("credential::https_only")
	case !slices.Contains(c.Methods, method):
		return nil, i18n.Errorf("credential::method_not_allowed", method, strings.Join(c.Methods, ", "))
	case len(in.Body) > maxProxyRequest:
		return nil, i18n.Errorf("credential::body_too_large", maxProxyRequest>>10)
	}
	return c.newRequest(ctx, method, u, in)
}

func (c *HTTPCredential) newRequest(ctx context.Context, method string, u *url.URL, in ProxyRequest) (*http.Request, error) {
	u.Fragment = ""
	var body io.Reader
	if in.Body != "" {
		body = strings.NewReader(in.Body)
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), body)
	if err != nil {
		return nil, i18n.Errorf("credential::invalid_url")
	}
	req.Header.Set("User-Agent", "Sayrud-Agent/1.0")
	if body != nil {
		req.Header.Set("Content-Type", lo.Ternary(json.Valid([]byte(in.Body)), "application/json", "text/plain; charset=utf-8"))
	}
	name, value := c.injected()
	for k, v := range in.Headers {
		key := http.CanonicalHeaderKey(strings.TrimSpace(k))
		if !headerNamePattern.MatchString(key) || strings.ContainsAny(v, "\r\n\x00") || slices.Contains(proxyHeaders, key) || key == http.CanonicalHeaderKey(name) {
			return nil, i18n.Errorf("credential::header_not_allowed", k)
		}
		req.Header.Set(key, v)
	}
	req.Header.Set(name, value)
	return req, nil
}

// Proxy sends the requests of the agents with the credentials.
type Proxy struct {
	Settings db.SettingsStore
}

// Prepare checks the request against the limits of the credential, nothing is sent yet. The errors are *i18n.Error.
func (p *Proxy) Prepare(ctx context.Context, c *HTTPCredential, in ProxyRequest) (*http.Request, error) {
	return c.check(ctx, in)
}

// Send sends the prepared request, it does not follow redirects: they would take the credential to another address. What goes wrong is told in the response,
// as the server may have carried out the request.
func (p *Proxy) Send(c *HTTPCredential, req *http.Request) *ProxyResponse {
	ctx, cancel := context.WithTimeout(req.Context(), proxyTimeout)
	defer cancel()
	client := &http.Client{
		Transport: &http.Transport{
			Proxy:               nil,
			DialContext:         guardedDialer(networkAllowlist(ctx, p.Settings)).DialContext,
			TLSHandshakeTimeout: 10 * time.Second,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	defer client.CloseIdleConnections()

	redact := c.redactor()
	explain := func(err error) string {
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			err = urlErr.Err
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return fmt.Sprintf("no response within %d seconds", int(proxyTimeout.Seconds()))
		}
		return redact.text(err.Error())
	}
	resp, err := client.Do(req.WithContext(ctx))
	if err != nil {
		return &ProxyResponse{Error: explain(err)}
	}
	defer func() { _ = resp.Body.Close() }()

	out := &ProxyResponse{Status: resp.StatusCode, Headers: map[string]string{}}
	for k, v := range resp.Header {
		if k != "Set-Cookie" {
			out.Headers[strings.ToLower(k)] = redact.text(strings.Join(v, ", "))
		}
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxProxyResponse+1))
	if err != nil {
		out.Error, out.Truncated = explain(err), true
	} else if len(raw) > maxProxyResponse {
		raw, out.Truncated = raw[:maxProxyResponse], true
	}
	if out.Truncated {
		// The last character may be cut off, and the credential as well.
		for n := 0; n < utf8.UTFMax && len(raw) > 0 && !utf8.Valid(raw); n++ {
			raw = raw[:len(raw)-1]
		}
	}
	if !utf8.Valid(raw) || bytes.IndexByte(raw, 0) >= 0 {
		out.Binary = true
		return out
	}
	out.Body = redact.text(string(raw))
	if out.Truncated {
		out.Body = redact.trimPartial(out.Body)
	}
	return out
}

// redactor replaces the forms in which a server may return the credential.
type redactor struct {
	forms    []string
	replacer *strings.Replacer
}

func (c *HTTPCredential) redactor() *redactor {
	var secrets []string
	switch c.Auth {
	case "basic":
		// The encoded pair is not a multiple of the encoded password.
		secrets = []string{c.Password, c.Username + ":" + c.Password}
	case "header":
		secrets = []string{c.Value}
	default:
		secrets = []string{c.Token}
	}
	r := &redactor{}
	for _, s := range secrets {
		if s == "" {
			continue
		}
		quoted, _ := json.Marshal(s)
		escaped := strings.Trim(string(quoted), `"`)
		r.forms = append(r.forms, s, escaped, strings.ReplaceAll(escaped, "/", `\/`), html.EscapeString(s), url.QueryEscape(s), url.PathEscape(s))
		for _, encoding := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
			r.forms = append(r.forms, encoding.EncodeToString([]byte(s)))
		}
	}
	r.forms = lo.Uniq(r.forms)
	// The longer ones are tried first, as they may start with a shorter one.
	slices.SortFunc(r.forms, func(a, b string) int { return len(b) - len(a) })
	r.replacer = strings.NewReplacer(lo.FlatMap(r.forms, func(s string, _ int) []string { return []string{s, redacted} })...)
	return r
}

func (r *redactor) text(s string) string {
	return r.replacer.Replace(s)
}

// trimPartial removes the beginning of the credential from the end of a text which is cut off there.
func (r *redactor) trimPartial(s string) string {
	cut := 0
	for _, form := range r.forms {
		for n := min(len(form)-1, len(s)); n > cut; n-- {
			if strings.HasSuffix(s, form[:n]) {
				cut = n
				break
			}
		}
	}
	return s[:len(s)-cut]
}

// prepareHTTPCredential checks the limits of an http credential and normalizes its hosts.
func prepareHTTPCredential(data map[string]interface{}, secrets map[string]string) error {
	hosts, err := parseHosts(Text(data["hosts"]))
	if err != nil {
		return err
	}
	data["hosts"] = strings.Join(hosts, "\n")
	name := http.CanonicalHeaderKey(Text(data["header"]))
	if name != "" && (!headerNamePattern.MatchString(name) || name != "Authorization" && slices.Contains(proxyHeaders, name)) {
		return i18n.Errorf("credential::invalid_field", "header")
	}
	for k, v := range secrets {
		if strings.ContainsAny(v, "\r\n\x00") {
			return i18n.Errorf("credential::invalid_field", k)
		}
	}
	return nil
}

// parseHosts returns the hosts separated by spaces, commas or lines, whose addresses are accepted as well. Any host, i.e. *, is not allowed.
func parseHosts(text string) ([]string, error) {
	var hosts []string
	for _, item := range strings.FieldsFunc(text, func(r rune) bool { return r == ',' || unicode.IsSpace(r) }) {
		host := item
		if u, err := url.Parse(item); err == nil && u.Host != "" {
			host = u.Hostname()
		}
		normalized, err := manifest.NormalizeHosts([]string{host})
		if err != nil || slices.Contains(normalized, "*") {
			return nil, i18n.Errorf("credential::invalid_host", item)
		}
		hosts = append(hosts, normalized...)
	}
	if hosts = lo.Uniq(hosts); len(hosts) > manifest.MaxHosts {
		return nil, i18n.Errorf("credential::too_many_hosts", manifest.MaxHosts)
	}
	return manifest.NormalizeHosts(hosts)
}

// widensHosts reports whether the hosts include any which the saved ones do not allow. Whoever saves them must know the credential, or could have it sent
// to a server of their own.
func widensHosts(saved []byte, hosts string) bool {
	var current HTTPCredential
	if err := json.Unmarshal(saved, &current); err != nil {
		return true
	}
	added, err := parseHosts(hosts)
	return err != nil || lo.SomeBy(added, func(h string) bool { return !manifest.HostAllowed(h, current.HostList()) })
}
