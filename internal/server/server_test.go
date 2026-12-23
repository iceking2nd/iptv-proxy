package server

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/iceking2nd/iptv-proxy/internal/proxy"
)

type fakeIGMP struct {
	mu     sync.Mutex
	joins  []string
	leaves []string
}

func (f *fakeIGMP) Join(g net.IP) error {
	f.mu.Lock()
	f.joins = append(f.joins, g.String())
	f.mu.Unlock()
	return nil
}

func (f *fakeIGMP) Leave(g net.IP) {
	f.mu.Lock()
	f.leaves = append(f.leaves, g.String())
	f.mu.Unlock()
}

func (f *fakeIGMP) snapshot() (joins, leaves []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.joins...), append([]string(nil), f.leaves...)
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("condition not met before timeout")
}

func TestStreamProxy(t *testing.T) {
	ig := &fakeIGMP{}
	mgr := proxy.NewManager(ig, proxy.Config{BufferSize: 16, MaxClients: 4})
	srv := New(mgr, Config{ContentType: "video/mpeg", EnableStatus: true, Version: "test"}, func() net.IP {
		return net.ParseIP("10.242.65.102")
	})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/udp/239.3.1.1:5000")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "video/mpeg" {
		t.Fatalf("content-type = %q", ct)
	}
	joins, _ := ig.snapshot()
	if len(joins) != 1 || joins[0] != "239.3.1.1" {
		t.Fatalf("joins = %v", joins)
	}

	mgr.HandleDatagram(net.ParseIP("239.3.1.1").To4(), 5000, []byte("payload1"))
	readCh := make(chan []byte, 1)
	go func() {
		buf := make([]byte, 8)
		_, _ = io.ReadFull(resp.Body, buf)
		readCh <- buf
	}()
	select {
	case got := <-readCh:
		if string(got) != "payload1" {
			t.Fatalf("got %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out reading stream")
	}
	_ = resp.Body.Close()
	waitFor(t, func() bool { return mgr.TotalClients() == 0 })
	waitFor(t, func() bool {
		_, leaves := ig.snapshot()
		return len(leaves) == 1 && leaves[0] == "239.3.1.1"
	})
}

func TestRTPAlias(t *testing.T) {
	ig := &fakeIGMP{}
	mgr := proxy.NewManager(ig, proxy.Config{BufferSize: 16})
	srv := New(mgr, Config{ContentType: "video/mpeg"}, nil)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	resp, err := http.Get(ts.URL + "/rtp/239.3.1.9:1234")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	joins, _ := ig.snapshot()
	if len(joins) != 1 || joins[0] != "239.3.1.9" {
		t.Fatalf("joins = %v", joins)
	}
}

func TestInvalidTargets(t *testing.T) {
	mgr := proxy.NewManager(&fakeIGMP{}, proxy.Config{BufferSize: 8})
	h := New(mgr, Config{ContentType: "video/mpeg"}, nil).Handler()
	cases := []struct {
		method string
		path   string
		code   int
	}{
		{http.MethodGet, "/udp/10.0.0.1:5000", http.StatusBadRequest},
		{http.MethodGet, "/udp/not-an-ip:5000", http.StatusBadRequest},
		{http.MethodGet, "/udp/239.3.1.1:0", http.StatusBadRequest},
		{http.MethodGet, "/udp/239.3.1.1:70000", http.StatusBadRequest},
		{http.MethodGet, "/udp/239.3.1.1", http.StatusBadRequest},
		{http.MethodPost, "/udp/239.3.1.1:5000", http.StatusMethodNotAllowed},
		{http.MethodGet, "/udp/", http.StatusBadRequest},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != tc.code {
			t.Errorf("%s %s -> %d, want %d", tc.method, tc.path, rec.Code, tc.code)
		}
	}
}

func TestMaxClients(t *testing.T) {
	ig := &fakeIGMP{}
	mgr := proxy.NewManager(ig, proxy.Config{BufferSize: 8, MaxClients: 1})
	srv := New(mgr, Config{ContentType: "video/mpeg"}, nil)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	resp, err := http.Get(ts.URL + "/udp/239.3.1.1:5000")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("first status = %d", resp.StatusCode)
	}
	resp2, err := http.Get(ts.URL + "/udp/239.3.1.2:5000")
	if err != nil {
		t.Fatal(err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("second status = %d, want 503", resp2.StatusCode)
	}
}

func TestStatusPageAssetsAndHealthz(t *testing.T) {
	ig := &fakeIGMP{}
	mgr := proxy.NewManager(ig, proxy.Config{BufferSize: 8})
	srv := New(mgr, Config{ContentType: "video/mpeg", EnableStatus: true, Version: "v1.2.3"}, nil)
	h := srv.Handler()

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/status", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status page code = %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Fatalf("status page content-type = %q", ct)
	}
	html := rec.Body.String()
	if !strings.Contains(html, `id="app"`) || !strings.Contains(html, `/assets/`) {
		t.Fatalf("status page does not look like embedded dashboard: %q", html)
	}
	re := regexp.MustCompile(`src="(/assets/[^"]+\.js)"`)
	matches := re.FindStringSubmatch(html)
	if len(matches) != 2 {
		t.Fatalf("cannot find asset script in index.html")
	}
	recAsset := httptest.NewRecorder()
	h.ServeHTTP(recAsset, httptest.NewRequest(http.MethodGet, matches[1], nil))
	if recAsset.Code != http.StatusOK || recAsset.Body.Len() == 0 {
		t.Fatalf("asset %s -> %d, len=%d", matches[1], recAsset.Code, recAsset.Body.Len())
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "ok") {
		t.Fatalf("healthz = %d %q", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `id="app"`) {
		t.Fatalf("root = %d", rec.Code)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/status", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /status = %d, want 405", rec.Code)
	}

	disabled := New(mgr, Config{ContentType: "video/mpeg", EnableStatus: false}, nil)
	rec = httptest.NewRecorder()
	disabled.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/status", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("disabled status = %d, want 404", rec.Code)
	}
	rec = httptest.NewRecorder()
	disabled.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), `id="app"`) {
		t.Fatalf("disabled root should be plain text, got %d %q", rec.Code, rec.Body.String())
	}
}

type wsStatus struct {
	Version       string                `json:"version"`
	Uptime        string                `json:"uptime"`
	UptimeSeconds int64                 `json:"uptime_seconds"`
	Time          string                `json:"time"`
	LeaseIP       string                `json:"lease_ip"`
	Clients       int                   `json:"clients"`
	Sessions      []proxy.SessionStatus `json:"sessions"`
	Totals        struct {
		Sessions int    `json:"sessions"`
		Packets  uint64 `json:"packets"`
		Bytes    uint64 `json:"bytes"`
		Dropped  uint64 `json:"dropped"`
	} `json:"totals"`
}

func readWSStatus(t *testing.T, conn *websocket.Conn, timeout time.Duration) wsStatus {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(timeout))
	_, data, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("read ws message: %v", err)
	}
	var st wsStatus
	if err := json.Unmarshal(data, &st); err != nil {
		t.Fatalf("unmarshal status %q: %v", string(data), err)
	}
	return st
}

func TestStatusWebSocketPush(t *testing.T) {
	ig := &fakeIGMP{}
	mgr := proxy.NewManager(ig, proxy.Config{BufferSize: 8, MaxClients: 4})
	srv := New(mgr, Config{
		ContentType:    "video/mpeg",
		EnableStatus:   true,
		Version:        "v1.2.3",
		StatusInterval: 20 * time.Millisecond,
	}, func() net.IP { return net.ParseIP("10.242.65.102") })
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/status"
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("dial ws: %v", err)
	}
	defer conn.Close()

	first := readWSStatus(t, conn, 2*time.Second)
	if first.Version != "v1.2.3" || first.LeaseIP != "10.242.65.102" || first.Clients != 0 || len(first.Sessions) != 0 {
		t.Fatalf("unexpected first snapshot: %+v", first)
	}
	if first.Sessions == nil {
		t.Fatal("sessions must be an empty array, not null")
	}
	if first.UptimeSeconds < 0 || first.Time == "" || first.Uptime == "" {
		t.Fatalf("missing uptime/time fields: %+v", first)
	}

	// Server must push periodic updates without any client request.
	second := readWSStatus(t, conn, 2*time.Second)
	if second.UptimeSeconds < first.UptimeSeconds {
		t.Fatalf("uptime went backwards: %d -> %d", first.UptimeSeconds, second.UptimeSeconds)
	}

	group := net.ParseIP("239.3.1.1").To4()
	sub, err := mgr.Subscribe(group, 5000)
	if err != nil {
		t.Fatal(err)
	}
	mgr.HandleDatagram(group, 5000, []byte("abcd"))
	mgr.HandleDatagram(group, 5000, []byte("efgh"))

	deadline := time.Now().Add(2 * time.Second)
	var st wsStatus
	for {
		st = readWSStatus(t, conn, time.Until(deadline))
		if st.Clients == 1 && len(st.Sessions) == 1 && st.Totals.Packets == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("did not receive updated session status: %+v", st)
		}
	}
	if st.Sessions[0].Group != "239.3.1.1" || st.Sessions[0].Port != 5000 || st.Sessions[0].Clients != 1 {
		t.Fatalf("unexpected session snapshot: %+v", st.Sessions[0])
	}
	if st.Totals.Sessions != 1 || st.Totals.Bytes != 8 {
		t.Fatalf("unexpected totals: %+v", st.Totals)
	}

	mgr.Unsubscribe(sub)
	deadline = time.Now().Add(2 * time.Second)
	for {
		st = readWSStatus(t, conn, time.Until(deadline))
		if st.Clients == 0 && len(st.Sessions) == 0 && st.Totals.Sessions == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("did not receive empty session status after unsubscribe: %+v", st)
		}
	}
}

func TestStatusWebSocketDisabled(t *testing.T) {
	mgr := proxy.NewManager(&fakeIGMP{}, proxy.Config{BufferSize: 8})
	srv := New(mgr, Config{ContentType: "video/mpeg", EnableStatus: false}, nil)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/status"
	_, resp, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err == nil {
		t.Fatal("expected websocket dial to fail when status disabled")
	}
	if resp == nil || resp.StatusCode != http.StatusNotFound {
		code := 0
		if resp != nil {
			code = resp.StatusCode
		}
		t.Fatalf("status code = %d, want 404", code)
	}
}
