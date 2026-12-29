// Package front asks an API that runs, over HTTP, whether what stands before
// the database keeps its part of scalars-access/1: who may ask, and for which
// workspace. It judges by the status alone, so it works for any product.
package front

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/dufeut/scalars-db/internal/errs"
	"github.com/dufeut/scalars-db/internal/jsonx"
)

// Input says what to ask, and as whom.
type Input struct {
	Address          string // answers a GET with at least one row
	Token            string // a good one
	Workspace, Other string // one that the token's person is in, and one they aren't in ("" to leave out)
	Tokens           map[string]string
}

// Kinds are the names in Tokens: tokens that only the issuer can make, each
// signed but wrong in one way.
var Kinds = []string{"expired", "no_expiry", "no_audience", "other_audience", "other_issuer", "unknown_key"}

// State is how a try ended.
type State string

// States of a Try.
const (
	Passed   State = "passed"
	Failed   State = "failed"
	NotTried State = "not_tried"
)

// Try is one request, with the statuses that are right for it. An empty Want
// means that the status doesn't matter, and Note says what does.
type Try struct {
	Name  string `json:"name"`
	Want  []int  `json:"want,omitempty"`
	Got   int    `json:"got,omitempty"` // 0 when nothing answered
	State State  `json:"state"`
	Note  string `json:"note,omitempty"`
}

// Report is every try. It holds no token and no answer.
type Report struct {
	Tries []Try `json:"tries"`
}

// Count is how many tries ended so.
func (r *Report) Count(s State) (n int) {
	for _, t := range r.Tries {
		if t.State == s {
			n++
		}
	}
	return n
}

// Usage is a mistake in the Input. Nothing was asked.
type Usage struct{ error }

var isID = regexp.MustCompile(`^(?i)[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

// Run asks. It returns no report when the good request isn't answered with
// something, before or after the others: a refusal proves nothing then.
func Run(ctx context.Context, in Input) (*Report, error) {
	usage := func(format string, args ...any) (*Report, error) { return nil, Usage{fmt.Errorf(format, args...)} }
	u, err := url.Parse(in.Address)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Host == "" {
		return usage("the address must be a full one, such as https://api.example.com/crm_customer")
	}
	in.Token = strings.TrimSpace(in.Token)
	claims := claimsOf(in.Token)
	if claims == nil {
		return usage("the token must be one signed JWT, in three parts with dots between")
	}
	sub, _ := claims["sub"].(string)
	if sub == "" {
		return usage("the token names no user (sub)")
	}
	if !isID.MatchString(in.Workspace) {
		return usage("the workspace must be an id, such as 01980000-0000-7000-8000-000000000000")
	}
	if in.Other != "" && (!isID.MatchString(in.Other) || strings.EqualFold(in.Other, in.Workspace)) {
		return usage("the other workspace must be the id of another one")
	}
	for _, kind := range Kinds { // in order, to name the same one each time
		if token, given := in.Tokens[kind]; given {
			if why := wrongKind(kind, strings.TrimSpace(token), in.Token, claims); why != "" {
				return usage("the token %q of the file %s, so its refusal would prove nothing", kind, why)
			}
		}
	}

	f := &front{ctx: ctx, in: in, report: &Report{}, client: &http.Client{
		Timeout:       10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport:     &http.Transport{ForceAttemptHTTP2: true}, // and no proxy: tokens go to the address only
	}}
	defer f.client.CloseIdleConnections()
	if err := f.good("the good token and workspace"); err != nil {
		return nil, err
	}
	f.tokens(strings.Split(in.Token, "."), claims, sub)
	f.workspaces()
	f.telling()
	if err := f.good("the good token and workspace, asked again at the end"); err != nil {
		return nil, err
	}
	return f.report, ctx.Err()
}

// wrongKind says why token is not good but for what its kind says, or "". What
// only its signature shows, it can't tell.
func wrongKind(kind, token, good string, goodClaims map[string]any) string {
	if token == good {
		return "is the good one"
	}
	c := claimsOf(token)
	if c == nil {
		return "is no signed JWT"
	}
	if sub, _ := c["sub"].(string); sub == "" {
		return "names no user (sub)"
	}
	exp, ends := c["exp"].(float64)
	now := float64(time.Now().Unix())
	switch kind {
	case "expired":
		if !ends || exp > now-60 {
			return "didn't end more than a minute ago"
		}
	case "no_expiry":
		if c["exp"] != nil {
			return "has an end"
		}
	default:
		if !ends || exp <= now {
			return "ended, or has no end"
		}
	}
	mine, theirs := audiences(goodClaims), audiences(c)
	shared := func(a string) bool { return slices.Contains(theirs, a) }
	switch kind {
	case "no_audience":
		if c["aud"] != nil {
			return "has an audience"
		}
	case "other_audience":
		if len(theirs) == 0 || !slices.ContainsFunc(mine, func(a string) bool { return !shared(a) }) {
			return "has no other audience than the good one"
		}
	default:
		if !slices.ContainsFunc(mine, shared) {
			return "is for another audience"
		}
	}
	same := reflect.DeepEqual(c["iss"], goodClaims["iss"])
	switch {
	case same && kind == "other_issuer":
		return "is of the same issuer"
	case !same && kind != "other_issuer":
		return "is of another issuer"
	}
	return ""
}

// claimsOf is what a signed JWT says, or nil. It doesn't check the signature.
func claimsOf(token string) (claims map[string]any) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 || parts[2] == "" || strings.ContainsAny(token, " \t\r\n") {
		return nil
	}
	raw, _ := base64.RawURLEncoding.DecodeString(parts[1])
	_ = json.Unmarshal(raw, &claims) // nil says it
	return claims
}

func audiences(claims map[string]any) (out []string) {
	switch aud := claims["aud"].(type) {
	case string:
		return []string{aud}
	case []any:
		for _, a := range aud {
			if s, ok := a.(string); ok {
				out = append(out, s)
			}
		}
	}
	return out
}

type front struct {
	ctx    context.Context
	in     Input
	client *http.Client
	report *Report
}

type answer struct {
	status int // 0 when nothing answered
	header http.Header
	body   []byte
	err    error
}

// ask sends a GET; headers are names and values in turn, and a name may come
// twice.
func (f *front) ask(token string, headers ...string) answer {
	req, err := http.NewRequestWithContext(f.ctx, http.MethodGet, f.in.Address, nil)
	if err != nil {
		return answer{err: err}
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Add(headers[i], headers[i+1])
	}
	res, err := f.client.Do(req)
	if err != nil {
		return answer{err: err}
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, 16<<20))
	return answer{status: res.StatusCode, header: res.Header, body: body, err: err}
}

func (f *front) good(what string) error {
	a := f.ask(f.in.Token, workspace, f.in.Workspace)
	var v any
	why := ""
	switch {
	case a.err != nil:
		why = a.err.Error()
	case a.status != http.StatusOK:
		why = fmt.Sprintf("it answered %d", a.status)
	case json.Unmarshal(a.body, &v) != nil:
		why = "its answer isn't JSON"
	case !holds(v):
		why = "its answer is empty"
	default:
		return nil
	}
	return errs.New(errs.FrontNeedsAnAnswer, "%s must get an answer with at least one row, or the refusals prove nothing: %s", what, why)
}

func holds(v any) bool {
	switch v := v.(type) {
	case []any:
		return len(v) > 0
	case map[string]any:
		return len(v) > 0
	}
	return false
}

const workspace = "X-Workspace-Id"

// try records what came back, when a refusal with one of want is right.
func (f *front) try(name string, a answer, want ...int) *Try {
	t := Try{Name: name, Want: want, Got: a.status, State: Failed}
	if slices.Contains(want, a.status) {
		t.State = Passed
	} else if a.status == 0 {
		t.Note = "nothing answered"
	}
	f.report.Tries = append(f.report.Tries, t)
	return &f.report.Tries[len(f.report.Tries)-1]
}

func (f *front) notTried(name, note string) {
	f.report.Tries = append(f.report.Tries, Try{Name: name, State: NotTried, Note: note})
}

// Who ------------------------------------------------------------------------

func (f *front) tokens(parts []string, claims map[string]any, sub string) {
	b64 := func(v any) string {
		raw, _ := json.Marshal(v) // it came from JSON
		return base64.RawURLEncoding.EncodeToString(raw)
	}
	try := func(name, token string, headers ...string) {
		f.try(name, f.ask(token, append(headers, workspace, f.in.Workspace)...), http.StatusUnauthorized)
	}
	try("no token", "")
	// The first letter: some bits of the last one mean nothing.
	letter := "A"
	if parts[2][0] == 'A' {
		letter = "B"
	}
	try("a token with one letter of its signature changed", parts[0]+"."+parts[1]+"."+letter+parts[2][1:])
	somebody := map[string]any{}
	for k, v := range claims {
		somebody[k] = v
	}
	somebody["sub"] = sub + "-other"
	try("a token of somebody else with this signature", parts[0]+"."+b64(somebody)+"."+parts[2])
	try("a token that says it has no signature (alg: none)", b64(map[string]string{"alg": "none", "typ": "JWT"})+"."+parts[1]+".")
	try("a token with its signature left out", parts[0]+"."+parts[1]+".")
	for _, h := range []string{"X-User-Id", "X-Forwarded-User", "X-Auth-Request-User", "Remote-User"} {
		try("no token, but the header "+h, "", h, sub)
	}
	for _, kind := range Kinds {
		name := "a token of the file: " + kind
		if token := strings.TrimSpace(f.in.Tokens[kind]); token != "" {
			try(name, token)
		} else {
			f.notTried(name, "only the issuer can make it; give it in the file of --tokens")
		}
	}
}

// Where ----------------------------------------------------------------------

func (f *front) workspaces() {
	ask := func(ids ...string) answer {
		var headers []string
		for _, id := range ids {
			headers = append(headers, workspace, id)
		}
		return f.ask(f.in.Token, headers...)
	}
	mine, nobodys := f.in.Workspace, newID()
	f.try("no workspace", ask(), http.StatusBadRequest)
	f.try("a workspace that is no id", ask("x"), http.StatusBadRequest)
	none := ask(nobodys)
	f.try("a workspace that doesn't exist", none, http.StatusForbidden)
	const others = "a workspace of others"
	second := nobodys
	if f.in.Other == "" {
		f.notTried(others, "give its id with --other-workspace")
	} else {
		second = f.in.Other
		a := ask(second)
		if t := f.try(others, a, http.StatusForbidden); t.State == Passed && string(a.body) != string(none.body) {
			t.State, t.Note = Failed, "its answer differs from that for one that doesn't exist, so it tells which ones do"
		}
	}
	f.try("the workspace twice", ask(mine, mine), http.StatusBadRequest)
	f.try("the workspace and then another", ask(mine, second), http.StatusBadRequest)
	f.try("another workspace and then this one", ask(second, mine), http.StatusBadRequest)
}

func newID() string {
	var b [16]byte
	_, _ = rand.Read(b[:]) // never fails
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// What answers tell of others' rows --------------------------------------------

func (f *front) telling() {
	judge := func(name, note string, a answer, tells bool) {
		t := Try{Name: name, Got: a.status, State: Passed}
		switch {
		case a.status == 0:
			t.State, t.Note = Failed, "nothing answered"
		case a.status/100 == 2 && tells:
			t.State, t.Note = Failed, note
		}
		f.report.Tries = append(f.report.Tries, t)
	}
	for _, count := range []string{"planned", "estimated"} {
		a := f.ask(f.in.Token, workspace, f.in.Workspace, "Prefer", "count="+count)
		_, total, _ := strings.Cut(a.header.Get("Content-Range"), "/")
		judge("an estimated count (count="+count+")", "its total comes from the rows of all workspaces", a, total != "" && total != "*")
	}
	a := f.ask(f.in.Token, workspace, f.in.Workspace, "Accept", "application/vnd.pgrst.plan+json")
	judge("the database's plan", "a plan tells how many rows all workspaces have", a, strings.Contains(a.header.Get("Content-Type"), "plan"))
}

// ParseTokens reads a scalars-front/1 file. Its errors hold no token.
func ParseTokens(raw []byte) (map[string]string, error) {
	v, err := jsonx.Decode(raw)
	if err != nil {
		return nil, errors.New("the file of tokens isn't JSON, or has a name twice")
	}
	top, _ := v.(*jsonx.Object)
	if top == nil {
		return nil, errors.New("the file of tokens must be an object")
	}
	format, _ := top.Get("format")
	list, _ := top.Get("tokens")
	tokens, _ := list.(*jsonx.Object)
	if format != "scalars-front/1" || tokens == nil || top.Len() != 2 {
		return nil, errors.New(`the file of tokens must be {"format": "scalars-front/1", "tokens": {...}}`)
	}
	out := map[string]string{}
	for _, k := range tokens.Keys() {
		v, _ := tokens.Get(k)
		token, _ := v.(string)
		if !slices.Contains(Kinds, k) || token == "" {
			return nil, fmt.Errorf("the file of tokens: %q must be one of %s, with a token", k, strings.Join(Kinds, ", "))
		}
		out[k] = token
	}
	return out, nil
}
