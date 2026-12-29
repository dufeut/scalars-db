// Package apitest runs PostgREST, and Caddy before it, with the files of
// docs/postgrest and a database of its own, and makes the tokens for them.
package apitest

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	at "github.com/dufeut/scalars-db/internal/accesstest"
	"github.com/jackc/pgx/v5/pgxpool"
)

// The versions that the page names.
const (
	PostgREST = "postgrest/postgrest:v18.0"
	Caddy     = "caddy:2.11.9-alpine"
	shell     = "postgres:18-alpine" // has sh and psql, for keys.sh
)

// Bench is an API that runs.
type Bench struct {
	Direct, Front string // addresses of PostgREST, and of Caddy before it
	Pool          *pgxpool.Pool

	t     *testing.T
	uri   string // of the API's login, as seen from a container
	dir   string // of the key file
	keys  map[string]*ecdsa.PrivateKey
	name  string
	files string
}

// New starts an API on a database that prepare fills; env adds settings of
// PostgREST, by the names of its environment variables.
func New(t *testing.T, envVar string, env map[string]string, prepare func(*pgxpool.Pool)) *Bench {
	t.Helper()
	if err := exec.Command("docker", "version").Run(); err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal("the tests over HTTP need Docker: ", err)
		}
		t.Skip("needs Docker")
	}
	pool, admin := at.New(t, envVar)
	b := &Bench{Pool: pool, t: t, dir: t.TempDir(), keys: map[string]*ecdsa.PrivateKey{}, name: "scalars-test-" + random()}
	files, err := filepath.Abs("docs/postgrest")
	if err != nil {
		t.Fatal(err)
	}
	b.files = files

	login, password := "scalars_test_login_"+random(), random()
	ctx := context.Background()
	if _, err := admin.Exec(ctx, fmt.Sprintf(`CREATE ROLE %[1]s LOGIN NOINHERIT PASSWORD '%[2]s'; GRANT %[3]s, %[3]s_anon, "%[4]s" TO %[1]s`, login, password, at.User, at.Iss)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := admin.Exec(ctx, `DROP ROLE `+login); err != nil {
			t.Errorf("apitest: %v", err)
		}
	})
	prepare(pool)

	c := pool.Config().ConnConfig
	b.uri = fmt.Sprintf("postgres://%s:%s@%s:%d/%s", login, password, host(c.Host), c.Port, c.Database)
	b.AddKey("a")
	b.Keys("a")

	args := []string{"run", "-d", "--name", b.name, "--add-host", "host.docker.internal:host-gateway",
		"-p", "127.0.0.1::3000", "-p", "127.0.0.1::80",
		"-v", b.files + ":/etc/postgrest:ro", "-v", b.dir + ":/etc/postgrest-keys:ro",
		"-e", "PGRST_DB_URI=" + b.uri, "-e", "PGRST_JWT_AUD=" + at.Aud}
	for k, v := range env {
		args = append(args, "-e", k+"="+v)
	}
	t.Cleanup(func() {
		if t.Failed() {
			out, _ := exec.Command("docker", "logs", "--tail", "20", b.name).CombinedOutput()
			t.Logf("PostgREST: %s", out)
		}
		_ = exec.Command("docker", "rm", "-f", b.name+"-caddy", b.name).Run()
	})
	docker(t, append(args, PostgREST, "postgrest", "/etc/postgrest/postgrest.conf")...)
	// In the network of PostgREST, as if both were in one of their own.
	docker(t, "run", "-d", "--name", b.name+"-caddy", "--network", "container:"+b.name,
		"-v", b.files+":/etc/caddy:ro", "-e", "SITE_ADDRESS=:80", "-e", "POSTGREST=localhost:3000", Caddy)
	b.Direct, b.Front = b.port("3000"), b.port("80")
	b.Wait("the API", func() bool { return b.Get(b.Front+"/", "").Status == http.StatusUnauthorized })
	return b
}

func (b *Bench) port(inside string) string {
	out := docker(b.t, "port", b.name, inside+"/tcp")
	return "http://" + strings.TrimSpace(strings.SplitN(out, "\n", 2)[0])
}

// Wait waits until ok, for at most 20 seconds.
func (b *Bench) Wait(what string, ok func() bool) {
	b.t.Helper()
	for end := time.Now().Add(20 * time.Second); !ok(); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(end) {
			b.t.Fatalf("%s: not after 20 seconds", what)
		}
	}
}

// Keys and tokens ------------------------------------------------------------

// AddKey makes a key that Token can use. PostgREST doesn't know it yet.
func (b *Bench) AddKey(kid string) {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		b.t.Fatal(err)
	}
	b.keys[kid] = k
}

// KeySet is the public part of these keys, as an issuer publishes it.
func (b *Bench) KeySet(kids ...string) string {
	set := []map[string]string{}
	for _, kid := range kids {
		p, err := b.keys[kid].PublicKey.Bytes() // 4, x, y
		if err != nil {
			b.t.Fatal(err)
		}
		set = append(set, map[string]string{"kty": "EC", "crv": "P-256", "alg": "ES256", "use": "sig", "kid": kid, "x": b64(p[1:33]), "y": b64(p[33:])})
	}
	return `{"keys":` + text(set) + `}`
}

// Keys writes the file of keys, without telling PostgREST.
func (b *Bench) Keys(kids ...string) {
	file := filepath.Join(b.dir, "jwks.json")
	_ = os.Remove(file) // on Linux it is root's once keys.sh wrote it, so it can't be written over
	if err := os.WriteFile(file, []byte(b.KeySet(kids...)), 0o644); err != nil {
		b.t.Fatal(err)
	}
}

// KeyFile is what is in the file of keys.
func (b *Bench) KeyFile() string {
	raw, err := os.ReadFile(filepath.Join(b.dir, "jwks.json"))
	if err != nil {
		b.t.Fatal(err)
	}
	return string(raw)
}

// KeysScript runs keys.sh as the page says, for an address on this computer.
func (b *Bench) KeysScript(address string, env ...string) error {
	args := []string{"run", "--rm", "--add-host", "host.docker.internal:host-gateway", "-v", b.files + ":/etc/postgrest:ro", "-v", b.dir + ":/keys", "-e", "PGRST_DB_URI=" + b.uri}
	for _, e := range env {
		args = append(args, "-e", e)
	}
	u, err := url.Parse(address)
	if err != nil {
		return err
	}
	u.Host = strings.Replace(u.Host, u.Hostname(), host(u.Hostname()), 1)
	out, err := exec.Command("docker", append(args, shell, "sh", "/etc/postgrest/keys.sh", u.String(), "/keys/jwks.json")...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%w: %s", err, out)
	}
	return nil
}

// Token is a good token for "ann" with claims changed, or taken away by nil,
// signed with the key "a".
func (b *Bench) Token(claims map[string]any) string { return b.TokenBy("a", claims) }

// TokenBy is Token with another key.
func (b *Bench) TokenBy(kid string, claims map[string]any) string {
	c := map[string]any{"iss": at.Iss, "aud": at.Aud, "sub": "ann", "exp": time.Now().Add(time.Hour).Unix()}
	for k, v := range claims {
		if c[k] = v; v == nil {
			delete(c, k)
		}
	}
	signed := b64([]byte(text(map[string]string{"alg": "ES256", "typ": "JWT", "kid": kid}))) + "." + b64([]byte(text(c)))
	sum := sha256.Sum256([]byte(signed))
	r, s, err := ecdsa.Sign(rand.Reader, b.keys[kid], sum[:])
	if err != nil {
		b.t.Fatal(err)
	}
	var sig [64]byte
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	return signed + "." + b64(sig[:])
}

// ByText is a good token for "ann", but signed with a text that is no key pair:
// what PostgREST makes of a file of keys that it can't read.
func (b *Bench) ByText(secret string) string {
	signed := b64([]byte(`{"alg":"HS256","typ":"JWT"}`)) + "." + b64([]byte(text(map[string]any{"iss": at.Iss, "aud": at.Aud, "sub": "ann", "exp": time.Now().Add(time.Hour).Unix()})))
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(signed))
	return signed + "." + b64(mac.Sum(nil))
}

// Requests -------------------------------------------------------------------

// Answer is what came back.
type Answer struct {
	Status int
	Header http.Header
	Body   string
}

func (a Answer) String() string { return fmt.Sprintf("%d %s", a.Status, a.Body) }

// Get asks as Do does.
func (b *Bench) Get(url, token string, headers ...string) Answer {
	return b.Do("GET", url, token, "", headers...)
}

// Do sends one request; headers are names and values in turn, and a name may
// come twice. Status is 0 when nothing answered.
func (b *Bench) Do(method, url, token, body string, headers ...string) Answer {
	b.t.Helper()
	req, err := http.NewRequest(method, url, bytes.NewBufferString(body))
	if err != nil {
		b.t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Add(headers[i], headers[i+1])
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return Answer{Body: err.Error()}
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	return Answer{res.StatusCode, res.Header, string(raw)}
}

func docker(t *testing.T, args ...string) string {
	t.Helper()
	out, err := exec.Command("docker", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("docker %s: %v\n%s", args[0], err, out) // not the arguments: they hold a password
	}
	return string(out)
}

// host is a name of this computer as a container knows it.
func host(h string) string {
	if h == "localhost" || h == "127.0.0.1" || h == "::1" {
		return "host.docker.internal"
	}
	return h
}

func random() string {
	raw := make([]byte, 6)
	_, _ = rand.Read(raw) // never fails
	return hex.EncodeToString(raw)
}

func b64(raw []byte) string { return base64.RawURLEncoding.EncodeToString(raw) }

func text(v any) string {
	raw, _ := json.Marshal(v) // maps of text and numbers always marshal
	return string(raw)
}
