package front

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dufeut/scalars-db/contract"
	"github.com/dufeut/scalars-db/internal/errs"
)

const (
	mine  = "01980000-0000-7000-8000-00000000000a"
	other = "01980000-0000-7000-8000-00000000000b"
)

func b64(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }

// jwt makes a token with these claims changed, or taken away by nil.
func jwt(name string, change map[string]any) string {
	claims := map[string]any{"iss": "https://id.test", "aud": []string{"app"}, "sub": "user-7", "exp": 9999999999}
	for k, v := range change {
		if claims[k] = v; v == nil {
			delete(claims, k)
		}
	}
	raw, _ := json.Marshal(claims)
	return b64(`{"alg":"ES256","typ":"JWT"}`) + "." + b64(string(raw)) + "." + b64("a signature that only the issuer can make: "+name)
}

var good = jwt("good", nil)

var bad = map[string]string{
	"expired": jwt("1", map[string]any{"exp": 5}), "no_expiry": jwt("2", map[string]any{"exp": nil}),
	"no_audience": jwt("3", map[string]any{"aud": nil}), "other_audience": jwt("4", map[string]any{"aud": "other"}),
	"other_issuer": jwt("5", map[string]any{"iss": "https://evil.test"}), "unknown_key": jwt("6", nil),
}

// server answers as the contract says, but for one mistake.
func server(t *testing.T, mistake string) string {
	t.Helper()
	calls := 0
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		say := func(status int, body string) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
		}
		token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		parts := strings.Split(token, ".")
		signedIn := token == good
		switch mistake {
		case "no signature":
			signedIn = signedIn || len(parts) == 3 && !slices.Contains(slices.Collect(maps.Values(bad)), token)
		case "alg none":
			if len(parts) == 3 {
				head, _ := base64.RawURLEncoding.DecodeString(parts[0])
				signedIn = signedIn || strings.Contains(string(head), `"none"`)
			}
		case "header":
			signedIn = signedIn || r.Header.Get("X-User-Id") != ""
		case "expired":
			signedIn = signedIn || token == bad["expired"]
		case "all 401":
			signedIn = false
		case "stops":
			signedIn = signedIn && calls == 1
		case "redirect":
			if !signedIn {
				http.Redirect(w, r, "/sign-in", http.StatusFound)
				return
			}
		}
		if !signedIn {
			say(401, `{}`)
			return
		}
		ws := r.Header.Values("X-Workspace-Id")
		if len(ws) > 1 && mistake != "first of two" {
			say(400, `{}`)
			return
		}
		switch {
		case len(ws) == 0 || len(ws[0]) != len(mine):
			say(400, `{}`)
			return
		case ws[0] == other && mistake == "404":
			say(404, `{}`)
			return
		case ws[0] == other && mistake == "tells":
			say(403, `{"hint":"not yours"}`)
			return
		case ws[0] == other && mistake == "leaks":
			say(200, `[{"id":2}]`)
			return
		case ws[0] != mine:
			say(403, `{}`)
			return
		}
		if prefer := r.Header.Get("Prefer"); strings.Contains(prefer, "count=") {
			w.Header().Set("Content-Range", "0-0/*")
			if mistake == "planned" && strings.Contains(prefer, "planned") {
				w.Header().Set("Content-Range", "0-0/2000")
			}
		}
		if mistake == "plan" && strings.Contains(r.Header.Get("Accept"), "plan") {
			w.Header().Set("Content-Type", "application/vnd.pgrst.plan+json; charset=utf-8")
			_, _ = w.Write([]byte(`[{"Plan":{}}]`))
			return
		}
		switch mistake {
		case "empty":
			say(200, "[ ]\n")
		case "page":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<html>sign in</html>`))
		default:
			say(200, `[{"id":1}]`)
		}
	}))
	t.Cleanup(s.Close)
	return s.URL + "/crm_customer"
}

func input(address string) Input {
	return Input{Address: address, Token: good, Workspace: mine, Other: other, Tokens: bad}
}

func names(r *Report, s State) (out []string) {
	for _, t := range r.Tries {
		if t.State == s {
			out = append(out, t.Name)
		}
	}
	return out
}

func TestNamesEachMistake(t *testing.T) {
	for mistake, want := range map[string][]string{
		"": nil,
		"no signature": {"a token with one letter of its signature changed", "a token of somebody else with this signature",
			"a token that says it has no signature (alg: none)", "a token with its signature left out"},
		"alg none":     {"a token that says it has no signature (alg: none)"},
		"header":       {"no token, but the header X-User-Id"},
		"expired":      {"a token of the file: expired"},
		"first of two": {"the workspace twice", "the workspace and then another", "another workspace and then this one"},
		"404":          {"a workspace of others"},
		"tells":        {"a workspace of others"},
		"leaks":        {"a workspace of others"},
		"planned":      {"an estimated count (count=planned)"},
		"plan":         {"the database's plan"},
	} {
		t.Run(mistake, func(t *testing.T) {
			r, err := Run(context.Background(), input(server(t, mistake)))
			if err != nil {
				t.Fatal(err)
			}
			if got := names(r, Failed); !slices.Equal(got, want) {
				t.Errorf("failed %q, want %q", got, want)
			}
			if len(names(r, Passed)) < 20-len(want) || len(names(r, NotTried)) > 0 {
				t.Errorf("%+v", r.Tries)
			}
		})
	}
}

// Without a good answer, a refusal proves nothing.
func TestNeedsAnAnswer(t *testing.T) {
	for _, mistake := range []string{"all 401", "empty", "page", "stops"} {
		r, err := Run(context.Background(), input(server(t, mistake)))
		var e *errs.Error
		if !errors.As(err, &e) || e.Code != errs.FrontNeedsAnAnswer || r != nil {
			t.Errorf("%s: %+v, %v", mistake, r, err)
		}
	}
	if _, err := Run(context.Background(), input("http://127.0.0.1:1/x")); err == nil {
		t.Error("nothing answers there")
	}
}

// A page to sign in is for browsers; an API says 401. The tokens never go
// where a redirect points.
func TestFollowsNoRedirect(t *testing.T) {
	r, err := Run(context.Background(), input(server(t, "redirect")))
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range r.Tries {
		if x.State == Failed && x.Got != http.StatusFound {
			t.Errorf("%+v", x)
		}
	}
	if len(names(r, Failed)) == 0 {
		t.Error("a redirect passed for a 401")
	}

	var elsewhere atomic.Int32
	to := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { elsewhere.Add(1) }))
	defer to.Close()
	from := httptest.NewServer(http.RedirectHandler(to.URL, http.StatusTemporaryRedirect))
	defer from.Close()
	if _, err := Run(context.Background(), input(from.URL)); err == nil {
		t.Error("a redirect is no good answer")
	}
	if elsewhere.Load() != 0 {
		t.Error("followed")
	}
}

func TestSaysWhatItDidNotTry(t *testing.T) {
	in := input(server(t, ""))
	in.Other, in.Tokens = "", map[string]string{"expired": bad["expired"]}
	r, err := Run(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"a token of the file: no_expiry", "a token of the file: no_audience", "a token of the file: other_audience", "a token of the file: other_issuer", "a token of the file: unknown_key", "a workspace of others"}
	if got := names(r, NotTried); !slices.Equal(got, want) {
		t.Errorf("%q", got)
	}
	if len(names(r, Failed)) > 0 {
		t.Errorf("%+v", r.Tries)
	}
}

func TestBadInput(t *testing.T) {
	address := server(t, "")
	for name, change := range map[string]func(*Input){
		"no address":                func(in *Input) { in.Address = "" },
		"no scheme":                 func(in *Input) { in.Address = "api.example.com/x" },
		"not http":                  func(in *Input) { in.Address = "ftp://example.com/x" },
		"no token":                  func(in *Input) { in.Token = " \n" },
		"a token that is no JWT":    func(in *Input) { in.Token = "secret-thing" },
		"a token without a user":    func(in *Input) { in.Token = b64(`{}`) + "." + b64(`{"exp":1}`) + ".x" },
		"two lines":                 func(in *Input) { in.Token = good + "\n" + good },
		"no workspace":              func(in *Input) { in.Workspace = "" },
		"a workspace that is no id": func(in *Input) { in.Workspace = "acme" },
		"the other is the same":     func(in *Input) { in.Other = strings.ToUpper(mine) },
		"a file's token is the good one": func(in *Input) {
			in.Tokens = map[string]string{"expired": good}
		},
	} {
		in := input(address)
		change(&in)
		r, err := Run(context.Background(), in)
		var u Usage
		if !errors.As(err, &u) || r != nil {
			t.Errorf("%s: %v", name, err)
		}
		if err != nil && (strings.Contains(err.Error(), "secret-thing") || strings.Contains(err.Error(), good)) {
			t.Errorf("%s: the token is in %q", name, err)
		}
	}
	in := input(address)
	in.Token = good + "\r\n" // as a file ends
	if _, err := Run(context.Background(), in); err != nil {
		t.Error(err)
	}
}

func TestReportHoldsNoToken(t *testing.T) {
	r, err := Run(context.Background(), input(server(t, "no signature")))
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(r)
	for _, part := range append(strings.Split(good, "."), bad["expired"], "user-7") {
		if strings.Contains(string(raw), part) {
			t.Errorf("%q in %s", part, raw)
		}
	}
}

// The schema and the code know the same names.
func TestSchemaKinds(t *testing.T) {
	var s struct {
		Properties struct {
			Tokens struct{ Properties map[string]any }
		}
	}
	if err := json.Unmarshal(contract.FrontSchema, &s); err != nil {
		t.Fatal(err)
	}
	if got, want := slices.Sorted(maps.Keys(s.Properties.Tokens.Properties)), slices.Sorted(slices.Values(Kinds)); !slices.Equal(got, want) {
		t.Errorf("%q, %q", got, want)
	}
}

func TestParseTokens(t *testing.T) {
	got, err := ParseTokens([]byte(`{"format":"scalars-front/1","tokens":{"expired":"a.b.c"}}`))
	if err != nil || len(got) != 1 || got["expired"] != "a.b.c" {
		t.Errorf("%v, %v", got, err)
	}
	for _, raw := range []string{``, `[]`, `{"tokens":{}}`, `{"format":"scalars-front/2","tokens":{}}`, `{"format":"scalars-front/1"}`,
		`{"format":"scalars-front/1","tokens":{"expird":"SECRET"}}`, `{"format":"scalars-front/1","tokens":{"expired":""}}`,
		`{"format":"scalars-front/1","tokens":{"expired":1}}`, `{"format":"scalars-front/1","tokens":{},"more":1}`,
		`{"format":"scalars-front/1","tokens":{"expired":"SECRET","expired":"b"}}`} {
		if _, err := ParseTokens([]byte(raw)); err == nil || strings.Contains(err.Error(), "SECRET") {
			t.Errorf("%s: %v", raw, err)
		}
	}
}

// A token that is refused for another reason than its name proves nothing.
func TestTokensAreWhatTheySay(t *testing.T) {
	address := server(t, "")
	soon := time.Now().Add(-10 * time.Second).Unix()
	for name, c := range map[string]struct {
		kind, token string
	}{
		"no token at all":             {"other_audience", "eyJ..."},
		"ended long ago":              {"other_audience", jwt("", map[string]any{"aud": "other", "exp": 5})},
		"an unknown key's that ended": {"unknown_key", jwt("", map[string]any{"exp": 5})},
		"without an end":              {"no_audience", jwt("", map[string]any{"aud": nil, "exp": nil})},
		"expired, but still good":     {"expired", jwt("", nil)},
		"expired just now":            {"expired", jwt("", map[string]any{"exp": soon})},
		"expired without an end":      {"expired", jwt("", map[string]any{"exp": nil})},
		"no_expiry with one":          {"no_expiry", jwt("", nil)},
		"no_audience with one":        {"no_audience", jwt("", nil)},
		"this app's audience":         {"other_audience", jwt("", map[string]any{"aud": []string{"other", "app"}})},
		"other_audience without one":  {"other_audience", jwt("", map[string]any{"aud": nil})},
		"the same issuer":             {"other_issuer", jwt("", nil)},
		"expired, of another app":     {"expired", jwt("", map[string]any{"exp": 5, "aud": "other"})},
		"another issuer's key":        {"unknown_key", jwt("", map[string]any{"iss": "https://evil.test"})},
		"an issuer that is a list":    {"unknown_key", jwt("", map[string]any{"iss": []string{"x"}})},
		"nobody's":                    {"unknown_key", jwt("", map[string]any{"sub": nil})},
	} {
		in := input(address)
		in.Tokens = map[string]string{c.kind: c.token}
		_, err := Run(context.Background(), in)
		var u Usage
		if !errors.As(err, &u) || !strings.Contains(err.Error(), c.kind) || strings.Contains(err.Error(), c.token) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
