package route

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/IceWhaleTech/CasaOS-Common/utils/jwt"
	"github.com/IceWhaleTech/CasaOS-Common/utils/logger"
	"github.com/IceWhaleTech/CasaOS-MessageBus/codegen"
	"github.com/IceWhaleTech/CasaOS-MessageBus/model"
	"github.com/IceWhaleTech/CasaOS-MessageBus/repository"
	"github.com/IceWhaleTech/CasaOS-MessageBus/service"
	"github.com/gobwas/ws"
	"github.com/gobwas/ws/wsutil"
	golangjwt "github.com/golang-jwt/jwt/v4"
	"go.uber.org/goleak"
)

const (
	apiBase  = "/v2/message_bus"
	testSrc  = "Foo"
	testName = "Bar"
)

// once: services of earlier tests may still be logging
var initLog = sync.OnceFunc(logger.LogInitConsoleOnly)

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

type authEnv struct {
	srv  *httptest.Server
	priv *ecdsa.PrivateKey
	logs *syncBuffer
}

// newAuthEnv serves the REAL router. The test peer address is chosen per request via the
// X-Test-Peer header (the listener itself is always on loopback), optionally with
// X-Forwarded-For exactly as the gateway would set it.
func newAuthEnv(t *testing.T) *authEnv {
	t.Helper()

	initLog()

	priv, pub, err := jwt.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}

	prevKey, prevOut := getPublicKey, logOutput
	getPublicKey = func() (*ecdsa.PublicKey, error) { return pub, nil }
	logs := &syncBuffer{}
	logOutput = logs
	t.Cleanup(func() { getPublicKey, logOutput = prevKey, prevOut })

	repo, err := repository.NewDatabaseRepositoryInMemory()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { repo.Close() })

	services := service.NewServices(&repo)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	services.Start(&ctx)

	// separate sources keep the subscriptions of the different cases apart
	for _, src := range []string{testSrc, "Hdr", "Loop1", "Loop2"} {
		if _, err := services.EventTypeService.RegisterEventType(model.EventType{SourceID: src, Name: testName}); err != nil {
			t.Fatal(err)
		}
	}

	swagger, err := codegen.GetSwagger()
	if err != nil {
		t.Fatal(err)
	}

	router, err := NewAPIRouter(swagger, &services)
	if err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if peer := r.Header.Get("X-Test-Peer"); peer != "" {
			r.RemoteAddr = net.JoinHostPort(peer, "40000")
			r.Header.Del("X-Test-Peer")
		}
		router.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)

	return &authEnv{srv: srv, priv: priv, logs: logs}
}

func (e *authEnv) token(t *testing.T, issuer string, d time.Duration) string {
	t.Helper()
	tok, err := jwt.GenerateToken("u", e.priv, 1, issuer, d)
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

func (e *authEnv) noExpToken(t *testing.T) string {
	t.Helper()
	tok, err := golangjwt.NewWithClaims(golangjwt.SigningMethodES256, jwt.Claims{
		Username:         "u",
		ID:               1,
		RegisteredClaims: golangjwt.RegisteredClaims{Issuer: "casaos"},
	}).SignedString(e.priv)
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

type peer struct {
	name       string
	remote     string // test peer (RemoteAddr of the connection the router sees)
	xff        string
	exemptLoop bool
}

var (
	lanDirect  = peer{name: "lan-direct", remote: "192.168.1.50"}
	lanViaGW   = peer{name: "lan-via-gateway", remote: "127.0.0.1", xff: "192.168.1.50"} // what the gateway forwards
	lanSpoof   = peer{name: "lan-spoofs-xff-loopback", remote: "192.168.1.50", xff: "127.0.0.1"}
	loopNoXFF  = peer{name: "loopback-internal", remote: "127.0.0.1", exemptLoop: true}
	loopXFFLoc = peer{name: "loopback-xff-loopback", remote: "127.0.0.1", xff: "127.0.0.1", exemptLoop: true}
)

func (p peer) header(token string) http.Header {
	h := http.Header{}
	h.Set("X-Test-Peer", p.remote)
	if p.xff != "" {
		h.Set("X-Forwarded-For", p.xff)
	}
	if token != "" {
		h.Set("Authorization", token)
	}
	return h
}

func (e *authEnv) dialWS(p peer, path, header string) (net.Conn, int, error) {
	h := p.header(header)
	var status int
	d := ws.Dialer{
		Header:  ws.HandshakeHeaderHTTP(h),
		Timeout: 3 * time.Second,
		OnStatusError: func(s int, _ []byte, _ io.Reader) {
			status = s
		},
	}
	conn, br, hs, err := d.Dial(context.Background(), "ws://"+strings.TrimPrefix(e.srv.URL, "http://")+path)
	_ = br
	_ = hs
	if err == nil {
		status = http.StatusSwitchingProtocols
	}
	return conn, status, err
}

func (e *authEnv) do(t *testing.T, p peer, method, path, body string, tok string) int {
	t.Helper()
	req, _ := http.NewRequest(method, e.srv.URL+path, strings.NewReader(body))
	req.Header = p.header(tok)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, resp.Body)
	return resp.StatusCode
}

func TestWebSocketAuth(t *testing.T) {
	for _, p := range []peer{lanDirect, lanViaGW, lanSpoof} {
		t.Run(p.name, func(t *testing.T) {
			e := newAuthEnv(t)
			evPath := apiBase + "/event/" + testSrc
			good := e.token(t, "casaos", time.Hour)

			// tokenless upgrade is rejected (this was 101 on the released build)
			if conn, st, _ := e.dialWS(p, evPath, ""); st != http.StatusUnauthorized {
				if conn != nil {
					conn.Close()
				}
				t.Fatalf("tokenless upgrade: got %d want 401", st)
			}

			for name, bad := range map[string]string{
				"refresh":   e.token(t, "refresh", time.Hour),
				"expired":   e.token(t, "casaos", -time.Hour),
				"no-exp":    e.noExpToken(t),
				"other-iss": e.token(t, "evil", time.Hour),
				"garbage":   "not.a.jwt",
			} {
				if conn, st, _ := e.dialWS(p, evPath, bad); st != http.StatusUnauthorized {
					if conn != nil {
						conn.Close()
					}
					t.Fatalf("%s token via header: got %d want 401", name, st)
				}
				if conn, st, _ := e.dialWS(p, evPath+"?token="+url.QueryEscape(bad), ""); st != http.StatusUnauthorized {
					if conn != nil {
						conn.Close()
					}
					t.Fatalf("%s token via query: got %d want 401", name, st)
				}
			}

			// signed by another key
			other, _, _ := jwt.GenerateKeyPair()
			forged, _ := jwt.GenerateToken("u", other, 1, "casaos", time.Hour)
			if _, st, _ := e.dialWS(p, evPath+"?token="+forged, ""); st != http.StatusUnauthorized {
				t.Fatalf("forged token: got %d want 401", st)
			}

			// valid token via Authorization header (raw JWT, no Bearer)
			conn, st, err := e.dialWS(p, apiBase+"/event/Hdr", good)
			if st != http.StatusSwitchingProtocols {
				t.Fatalf("header token: got %d (%v) want 101", st, err)
			}
			conn.Close()

			// valid token via ?token= receives a published event
			conn, st, err = e.dialWS(p, evPath+"?token="+url.QueryEscape(good), "")
			if st != http.StatusSwitchingProtocols {
				t.Fatalf("query token: got %d (%v) want 101", st, err)
			}
			defer conn.Close()

			// the bus drops events nobody is ready to receive, so keep publishing until one arrives
			got := make(chan string, 1)
			go func() {
				_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
				msg, err := wsutil.ReadServerText(conn)
				if err != nil {
					got <- "ERR " + err.Error()
					return
				}
				got <- string(msg)
			}()
			for i := 0; ; i++ {
				e.do(t, loopNoXFF, http.MethodPost, apiBase+"/event/"+testSrc+"/"+testName, `{"k":"v"}`, "")
				select {
				case msg := <-got:
					if !strings.Contains(msg, `"k":"v"`) {
						t.Fatalf("event not received: %q", msg)
					}
					return
				case <-time.After(100 * time.Millisecond):
					if i > 40 {
						t.Fatal("event not received")
					}
				}
			}
		})
	}
}

func TestWebSocketActionAuth(t *testing.T) {
	e := newAuthEnv(t)
	path := apiBase + "/action/" + testSrc
	if _, st, _ := e.dialWS(lanViaGW, path, ""); st != http.StatusUnauthorized {
		t.Fatalf("tokenless action upgrade: got %d want 401", st)
	}
	conn, st, err := e.dialWS(lanViaGW, path+"?token="+e.token(t, "casaos", time.Hour), "")
	if st != http.StatusSwitchingProtocols {
		t.Fatalf("action with token: got %d (%v)", st, err)
	}
	conn.Close()
}

func TestWebSocketLoopbackExempt(t *testing.T) {
	e := newAuthEnv(t)
	for i, p := range []peer{loopNoXFF, loopXFFLoc} {
		conn, st, err := e.dialWS(p, apiBase+"/event/Loop"+string(rune('1'+i)), "")
		if st != http.StatusSwitchingProtocols {
			t.Fatalf("%s: internal tokenless upgrade got %d (%v) want 101", p.name, st, err)
		}
		conn.Close()
	}
}

func TestRESTAuth(t *testing.T) {
	e := newAuthEnv(t)
	good := e.token(t, "casaos", time.Hour)
	pub := apiBase + "/event/" + testSrc + "/" + testName

	for _, p := range []peer{lanDirect, lanViaGW, lanSpoof} {
		t.Run(p.name, func(t *testing.T) {
			if st := e.do(t, p, http.MethodGet, apiBase+"/event_type", "", ""); st != http.StatusUnauthorized {
				t.Fatalf("tokenless GET: %d", st)
			}
			// ?token= is NOT accepted on REST routes
			if st := e.do(t, p, http.MethodGet, apiBase+"/event_type?token="+good, "", ""); st != http.StatusUnauthorized {
				t.Fatalf("REST ?token=: %d want 401", st)
			}
			if st := e.do(t, p, http.MethodPost, pub, `{"a":"b"}`, ""); st != http.StatusUnauthorized {
				t.Fatalf("tokenless publish: %d", st)
			}
			if st := e.do(t, p, http.MethodPost, pub+"?token="+good, `{"a":"b"}`, ""); st != http.StatusUnauthorized {
				t.Fatalf("publish ?token=: %d want 401", st)
			}
			// the old Upgrade shortcut must not reach REST routes either
			req, _ := http.NewRequest(http.MethodGet, e.srv.URL+apiBase+"/event_type", nil)
			req.Header = p.header("")
			req.Header.Set("Upgrade", "websocket")
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if resp.StatusCode != http.StatusUnauthorized {
				t.Fatalf("REST GET with Upgrade header: %d want 401", resp.StatusCode)
			}
			// only access tokens count: a refresh (or any other issuer) token is not one
			for _, iss := range []string{"refresh", "evil"} {
				if st := e.do(t, p, http.MethodGet, apiBase+"/event_type", "", e.token(t, iss, time.Hour)); st != http.StatusUnauthorized {
					t.Fatalf("%s token GET: %d want 401", iss, st)
				}
				if st := e.do(t, p, http.MethodPost, pub, `{"a":"b"}`, e.token(t, iss, time.Hour)); st != http.StatusUnauthorized {
					t.Fatalf("%s token publish: %d want 401", iss, st)
				}
			}
			if st := e.do(t, p, http.MethodGet, apiBase+"/event_type", "", good); st != http.StatusOK {
				t.Fatalf("authorized GET: %d", st)
			}
			if st := e.do(t, p, http.MethodPost, pub, `{"a":"b"}`, good); st != http.StatusOK {
				t.Fatalf("authorized publish: %d", st)
			}
		})
	}

	for _, p := range []peer{loopNoXFF, loopXFFLoc} {
		if st := e.do(t, p, http.MethodGet, apiBase+"/event_type", "", ""); st != http.StatusOK {
			t.Fatalf("%s: internal tokenless GET: %d want 200", p.name, st)
		}
		if st := e.do(t, p, http.MethodPost, pub, `{"a":"b"}`, ""); st != http.StatusOK {
			t.Fatalf("%s: internal tokenless publish: %d want 200", p.name, st)
		}
	}
}

func TestStreamAuth(t *testing.T) {
	e := newAuthEnv(t)
	path := apiBase + "/stream"
	good := e.token(t, "casaos", time.Hour)

	for _, p := range []peer{lanDirect, lanViaGW, lanSpoof} {
		t.Run(p.name, func(t *testing.T) {
			for name, bad := range map[string]string{
				"none":    "",
				"refresh": e.token(t, "refresh", time.Hour),
				"expired": e.token(t, "casaos", -time.Hour),
				"no-exp":  e.noExpToken(t),
				"garbage": "not.a.jwt",
			} {
				if _, st, _ := e.dialWS(p, path, bad); st != http.StatusUnauthorized {
					t.Fatalf("%s token via header: got %d want 401", name, st)
				}
				if _, st, _ := e.dialWS(p, path+"?token="+url.QueryEscape(bad), ""); st != http.StatusUnauthorized {
					t.Fatalf("%s token via query: got %d want 401", name, st)
				}
			}
			for _, c := range [][2]string{{path, good}, {path + "?token=" + url.QueryEscape(good), ""}} {
				conn, st, err := e.dialWS(p, c[0], c[1])
				if st != http.StatusSwitchingProtocols {
					t.Fatalf("valid token: got %d (%v) want 101", st, err)
				}
				conn.Close()
			}
		})
	}

	for _, p := range []peer{loopNoXFF, loopXFFLoc} {
		conn, st, err := e.dialWS(p, path, "")
		if st != http.StatusSwitchingProtocols {
			t.Fatalf("%s: internal tokenless upgrade got %d (%v) want 101", p.name, st, err)
		}
		conn.Close()
	}
}

func TestStreamDeliversEveryEventAndAction(t *testing.T) {
	e := newAuthEnv(t)
	var conns []net.Conn
	for i := 0; i < 2; i++ {
		conn, st, err := e.dialWS(loopNoXFF, apiBase+"/stream", "")
		if st != http.StatusSwitchingProtocols {
			t.Fatalf("got %d (%v)", st, err)
		}
		defer conn.Close()
		_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		conns = append(conns, conn)
	}

	// subscribed before the 101 is read by the client, so nothing has to be retried
	time.Sleep(50 * time.Millisecond)
	e.do(t, loopNoXFF, http.MethodPost, apiBase+"/event/"+testSrc+"/"+testName, `{"k":"v"}`, "")
	e.do(t, loopNoXFF, http.MethodPost, apiBase+"/action_type", `[{"sourceID":"S","name":"Act","propertyTypeList":[]}]`, "")
	e.do(t, loopNoXFF, http.MethodPost, apiBase+"/action/S/Act", `{"a":"b"}`, "")

	for _, conn := range conns {
		var event model.Event
		var action model.Action
		for _, v := range []any{&event, &action} {
			msg, op, err := wsutil.ReadServerData(conn)
			if err != nil || op != ws.OpText {
				t.Fatalf("read: op %v err %v", op, err)
			}
			if err := json.Unmarshal(msg, v); err != nil {
				t.Fatal(err)
			}
		}
		if event.SourceID != testSrc || event.Name != testName || event.Properties["k"] != "v" || event.UUID == "" {
			t.Fatalf("event: %+v", event)
		}
		if action.SourceID != "S" || action.Name != "Act" || action.Properties["a"] != "b" {
			t.Fatalf("action: %+v", action)
		}
	}
}

func TestStreamPingAndCleanup(t *testing.T) {
	prev := streamPingInterval
	streamPingInterval = 100 * time.Millisecond
	t.Cleanup(func() { streamPingInterval = prev })

	e := newAuthEnv(t)
	before := goleak.IgnoreCurrent()

	// one client closes properly, one vanishes without a close frame, one goes silent (never pongs)
	var conns []net.Conn
	for i := 0; i < 3; i++ {
		conn, st, err := e.dialWS(loopNoXFF, apiBase+"/stream", "")
		if st != http.StatusSwitchingProtocols {
			t.Fatalf("got %d (%v)", st, err)
		}
		defer conn.Close()
		conns = append(conns, conn)
	}

	_ = conns[2].SetReadDeadline(time.Now().Add(5 * time.Second))
	frame, err := ws.ReadFrame(conns[2])
	if err != nil || frame.Header.OpCode != ws.OpPing {
		t.Fatalf("expected ping, got %v %v", frame.Header.OpCode, err)
	}

	if err := wsutil.WriteClientMessage(conns[0], ws.OpClose, ws.NewCloseFrameBody(ws.StatusNormalClosure, "")); err != nil {
		t.Fatal(err)
	}
	conns[1].Close()

	// the silent client is dropped: pings, then EOF
	for {
		if _, err := ws.ReadFrame(conns[2]); err != nil {
			if !errors.Is(err, io.EOF) {
				t.Fatalf("silent client not disconnected: %v", err)
			}
			break
		}
	}

	if err := goleak.Find(before); err != nil {
		t.Fatal(err)
	}
}

func TestRequestLogDoesNotContainToken(t *testing.T) {
	e := newAuthEnv(t)
	secret := "SECRET-TOKEN-VALUE"
	e.do(t, lanViaGW, http.MethodGet, apiBase+"/event/"+testSrc+"?token="+secret, "", "")
	e.do(t, lanViaGW, http.MethodGet, apiBase+"/stream?token="+secret, "", "")
	time.Sleep(100 * time.Millisecond)
	out := e.logs.String()
	if !strings.Contains(out, "/event/"+testSrc) {
		t.Fatalf("expected request to be logged, got %q", out)
	}
	if strings.Contains(out, secret) {
		t.Fatalf("token leaked into request log: %s", out)
	}
}

// TestRESTBehaviour pins request validation/handler behaviour so dependency bumps
// (kin-openapi, oapi-codegen runtime, echo) cannot silently change API answers.
func TestRESTBehaviour(t *testing.T) {
	e := newAuthEnv(t)
	for _, c := range []struct {
		method, path, body string
		want               int
	}{
		{http.MethodGet, "/event_type", "", 200},
		{http.MethodGet, "/event_type/Foo", "", 200},
		{http.MethodGet, "/event_type/Foo/Bar", "", 200},
		{http.MethodGet, "/event_type/Foo/Missing", "", 404},
		{http.MethodGet, "/action_type", "", 200},
		{http.MethodPost, "/event_type", `[{"sourceID":"S","name":"N","propertyTypeList":[{"name":"p"}]}]`, 200},
		{http.MethodPost, "/event_type", `[{"name":"N"}]`, 400}, // required fields missing
		{http.MethodPost, "/event_type", `{"not":"an array"}`, 400},
		{http.MethodPost, "/event_type", `not json`, 400},
		{http.MethodPost, "/event/Foo/Bar", `{"a":"b"}`, 200},
		{http.MethodPost, "/event/Foo/Bar", `{"a":1}`, 400},
		{http.MethodPost, "/event/Foo/Bar", `nope`, 400},
		{http.MethodPost, "/event/Foo/Missing", `{"a":"b"}`, 404},
		{http.MethodPost, "/action_type", `[{"sourceID":"S","name":"N","propertyTypeList":[]}]`, 200},
		// echo 4.10.2 panicked (connection reset) binding path params into a map here; fixed in 4.16
		{http.MethodPost, "/action/S/N", `{"a":"b"}`, 200},
		{http.MethodGet, "/nope", "", 400},
		{http.MethodDelete, "/event_type", "", 400},
	} {
		got := e.do(t, loopNoXFF, c.method, apiBase+c.path, c.body, "")
		t.Logf("%s %s %q -> %d", c.method, c.path, c.body, got)
		if got != c.want {
			t.Errorf("%s %s %q: got %d want %d", c.method, c.path, c.body, got, c.want)
		}
	}
}
