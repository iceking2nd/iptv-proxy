package server

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/gorilla/websocket"
	"github.com/sirupsen/logrus"

	"github.com/iceking2nd/iptv-proxy/internal/logging"
	"github.com/iceking2nd/iptv-proxy/internal/proxy"
	webui "github.com/iceking2nd/iptv-proxy/webui"
)

// Config configures the HTTP server.
type Config struct {
	ContentType    string
	EnableStatus   bool
	Version        string
	StatusInterval time.Duration
}

// Server exposes udpxy-compatible HTTP multicast endpoints and the status dashboard.
type Server struct {
	mgr            *proxy.Manager
	cfg            Config
	leaseProvider  func() net.IP
	started        time.Time
	mux            *http.ServeMux
	assets         http.Handler
	indexHTML      []byte
	statusInterval time.Duration
	upgrader       websocket.Upgrader
}

// New creates an HTTP server handler.
func New(mgr *proxy.Manager, cfg Config, leaseProvider func() net.IP) *Server {
	if cfg.ContentType == "" {
		cfg.ContentType = "video/mpeg"
	}
	interval := cfg.StatusInterval
	if interval <= 0 {
		interval = time.Second
	}
	s := &Server{
		mgr:            mgr,
		cfg:            cfg,
		leaseProvider:  leaseProvider,
		started:        time.Now(),
		mux:            http.NewServeMux(),
		statusInterval: interval,
	}
	if assetFS, err := fs.Sub(webui.Dist, "dist"); err == nil {
		s.assets = http.FileServer(http.FS(assetFS))
		s.indexHTML, _ = fs.ReadFile(assetFS, "index.html")
	} else {
		logging.WithFunc(0).WithError(err).Error("load embedded webui assets failed")
	}
	s.upgrader = websocket.Upgrader{
		ReadBufferSize:  1024,
		WriteBufferSize: 4096,
		CheckOrigin: func(r *http.Request) bool {
			origin := r.Header.Get("Origin")
			if origin == "" {
				return true
			}
			u, err := url.Parse(origin)
			if err != nil {
				return false
			}
			return strings.EqualFold(u.Host, r.Host)
		},
	}
	s.mux.HandleFunc("/udp/", s.handleStream)
	s.mux.HandleFunc("/rtp/", s.handleStream)
	s.mux.HandleFunc("/healthz", s.handleHealth)
	if s.assets != nil {
		s.mux.Handle("/assets/", s.assets)
	}
	s.mux.HandleFunc("/status", s.handleStatus)
	s.mux.HandleFunc("/", s.handleRoot)
	return s
}

// Handler returns the root HTTP handler.
func (s *Server) Handler() http.Handler { return s.mux }

func (s *Server) serveIndex(w http.ResponseWriter, r *http.Request) {
	if len(s.indexHTML) == 0 {
		http.Error(w, "frontend not embedded", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write(s.indexHTML)
}

func (s *Server) handleRoot(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	if s.cfg.EnableStatus && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
		s.serveIndex(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = fmt.Fprintln(w, "iptv-proxy")
	_, _ = fmt.Fprintln(w, "endpoints: /udp/<multicast-ip>:<port>, /rtp/<multicast-ip>:<port>, /status (WebSocket + dashboard), /healthz")
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = fmt.Fprintln(w, "ok")
}

// StatusTotals aggregates all active session counters.
type StatusTotals struct {
	Sessions int    `json:"sessions"`
	Packets  uint64 `json:"packets"`
	Bytes    uint64 `json:"bytes"`
	Dropped  uint64 `json:"dropped"`
}

type statusResponse struct {
	Version       string                `json:"version"`
	Uptime        string                `json:"uptime"`
	UptimeSeconds int64                 `json:"uptime_seconds"`
	Time          string                `json:"time"`
	LeaseIP       string                `json:"lease_ip"`
	Clients       int                   `json:"clients"`
	Sessions      []proxy.SessionStatus `json:"sessions"`
	Totals        StatusTotals          `json:"totals"`
}

func (s *Server) buildStatus() statusResponse {
	now := time.Now()
	uptime := now.Sub(s.started)
	if uptime < 0 {
		uptime = 0
	}
	sessions := s.mgr.Status()
	if sessions == nil {
		sessions = []proxy.SessionStatus{}
	}
	totals := StatusTotals{Sessions: len(sessions)}
	for _, sess := range sessions {
		totals.Packets += sess.Packets
		totals.Bytes += sess.Bytes
		totals.Dropped += sess.Dropped
	}
	lease := ""
	if s.leaseProvider != nil {
		if ip := s.leaseProvider(); ip != nil {
			lease = ip.String()
		}
	}
	return statusResponse{
		Version:       s.cfg.Version,
		Uptime:        uptime.Round(time.Second).String(),
		UptimeSeconds: int64(uptime.Seconds()),
		Time:          now.UTC().Format(time.RFC3339),
		LeaseIP:       lease,
		Clients:       s.mgr.TotalClients(),
		Sessions:      sessions,
		Totals:        totals,
	}
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	if !s.cfg.EnableStatus {
		http.NotFound(w, r)
		return
	}
	if websocket.IsWebSocketUpgrade(r) {
		s.handleStatusWebSocket(w, r)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	s.serveIndex(w, r)
}

func (s *Server) handleStatusWebSocket(w http.ResponseWriter, r *http.Request) {
	conn, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		logging.WithFunc(0).WithError(err).WithField("remote", r.RemoteAddr).Warn("status websocket upgrade failed")
		return
	}
	defer func() { _ = conn.Close() }()
	start := time.Now()
	logging.WithFunc(0).WithField("remote", r.RemoteAddr).Info("status websocket connected")
	defer func() {
		logging.WithFunc(0).WithFields(map[string]any{
			"remote":   r.RemoteAddr,
			"duration": time.Since(start).String(),
		}).Info("status websocket disconnected")
	}()

	disconnected := make(chan struct{})
	go func() {
		defer close(disconnected)
		conn.SetReadLimit(1024)
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	}()

	writeSnapshot := func() bool {
		payload, err := json.Marshal(s.buildStatus())
		if err != nil {
			logging.WithFunc(0).WithError(err).Error("marshal status snapshot failed")
			return false
		}
		_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
		if err := conn.WriteMessage(websocket.TextMessage, payload); err != nil {
			logging.WithFunc(0).WithError(err).WithField("remote", r.RemoteAddr).Debug("status websocket write failed")
			return false
		}
		return true
	}

	if !writeSnapshot() {
		return
	}
	ticker := time.NewTicker(s.statusInterval)
	defer ticker.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-disconnected:
			return
		case <-ticker.C:
			if !writeSnapshot() {
				return
			}
		}
	}
}

func parseStreamTarget(path string) (net.IP, uint16, error) {
	var rest string
	switch {
	case strings.HasPrefix(path, "/udp/"):
		rest = strings.TrimPrefix(path, "/udp/")
	case strings.HasPrefix(path, "/rtp/"):
		rest = strings.TrimPrefix(path, "/rtp/")
	default:
		return nil, 0, errors.New("unsupported stream path")
	}
	rest = strings.Trim(rest, "/")
	if rest == "" {
		return nil, 0, errors.New("missing multicast target")
	}
	host, portStr, err := net.SplitHostPort(rest)
	if err != nil {
		return nil, 0, fmt.Errorf("invalid target %q: %w", rest, err)
	}
	ip := net.ParseIP(host)
	if ip == nil || ip.To4() == nil {
		return nil, 0, fmt.Errorf("invalid ipv4 address %q", host)
	}
	v4 := ip.To4()
	if !v4.IsMulticast() {
		return nil, 0, fmt.Errorf("address %s is not multicast", v4)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return nil, 0, fmt.Errorf("invalid port %q", portStr)
	}
	return v4, uint16(port), nil
}

func (s *Server) handleStream(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	group, port, err := parseStreamTarget(r.URL.Path)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if logrus.IsLevelEnabled(logrus.TraceLevel) {
		logging.WithFunc(0).WithFields(map[string]any{
			"remote":          r.RemoteAddr,
			"method":          r.Method,
			"url":             r.URL.String(),
			"proto":           r.Proto,
			"request_headers": r.Header,
			"content_length":  r.ContentLength,
		}).Trace("http request received")
	}

	sub, err := s.mgr.Subscribe(group, port)
	if err != nil {
		if !errors.Is(err, proxy.ErrTooManyClients) {
			logging.WithFunc(0).WithError(err).WithFields(map[string]any{
				"group": group.String(), "port": port,
			}).Error("create stream subscription failed")
		}
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	defer s.mgr.Unsubscribe(sub)

	header := w.Header()
	header.Set("Content-Type", s.cfg.ContentType)
	header.Set("Cache-Control", "no-cache")
	header.Set("Pragma", "no-cache")
	header.Set("Connection", "close")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)
	if flusher != nil {
		flusher.Flush()
	}
	if logrus.IsLevelEnabled(logrus.TraceLevel) {
		logging.WithFunc(0).WithFields(map[string]any{
			"group":            group.String(),
			"port":             port,
			"response_headers": header,
			"status":           http.StatusOK,
		}).Trace("http response headers sent")
	}

	var packets, written uint64
	loggedFirst := false
	start := time.Now()
	for {
		select {
		case <-r.Context().Done():
			logging.WithFunc(0).WithFields(map[string]any{
				"group": group.String(), "port": port, "packets": packets,
				"bytes": written, "duration": time.Since(start).String(),
			}).Debug("stream client disconnected")
			return
		case <-sub.Done():
			return
		case payload := <-sub.C():
			packets++
			if logrus.IsLevelEnabled(logrus.TraceLevel) && !loggedFirst {
				sampleLen := len(payload)
				if sampleLen > 32 {
					sampleLen = 32
				}
				logging.WithFunc(0).WithFields(map[string]any{
					"group": group.String(), "port": port,
					"first_payload_len": len(payload),
					"first_payload_hex": hex.EncodeToString(payload[:sampleLen]),
				}).Trace("http response body first chunk")
				loggedFirst = true
			}
			n, werr := w.Write(payload)
			written += uint64(n)
			if werr != nil {
				logging.WithFunc(0).WithError(werr).WithFields(map[string]any{
					"group": group.String(), "port": port,
				}).Debug("stream write failed")
				return
			}
			if flusher != nil {
				flusher.Flush()
			}
		}
	}
}
