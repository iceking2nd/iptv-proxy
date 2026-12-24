package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeTempConfig(t *testing.T, content string) string {
	t.Helper()
	dir := t.TempDir()
	p := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoadFileWithAuthModes(t *testing.T) {
	p := writeTempConfig(t, `
log:
  level: debug
auth:
  interface: eth-auth
  mode: static
  static_ip: 10.242.65.102
  static_prefix: 17
  static_apply: false
  dhcp:
    hostname: test-host
    retry_interval: 3s
multicast:
  interface: eth-mc
  source_mac: 26:e3:48:e1:83:dd
  report_interval: 45s
  leave_delay: 5s
  max_query_delay: 2s
  send_leave: false
  report_mode: auth
  buffer_size: 128
  read_buffer_bytes: 1048576
http:
  listen: 10.244.215.4:80
  content_type: video/mpeg
  max_clients: 8
  enable_status: false
  status_interval: 2s
`)
	cfg, err := Load(p, "")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Log.Level != "debug" || cfg.Auth.Interface != "eth-auth" || cfg.Auth.Mode != "static" {
		t.Fatalf("unexpected auth config: %+v", cfg.Auth)
	}
	if cfg.Auth.StaticIP != "10.242.65.102" || cfg.Auth.StaticPrefix != 17 || cfg.Auth.StaticApply {
		t.Fatalf("unexpected static config: %+v", cfg.Auth)
	}
	if cfg.Auth.DHCP.Hostname != "test-host" || cfg.Auth.DHCP.RetryInterval != 3*time.Second {
		t.Fatalf("unexpected dhcp config: %+v", cfg.Auth.DHCP)
	}
	if cfg.Multicast.Interface != "eth-mc" || cfg.Multicast.SourceMAC != "26:e3:48:e1:83:dd" {
		t.Fatalf("unexpected multicast config: %+v", cfg.Multicast)
	}
	if cfg.Multicast.ReportInterval != 45*time.Second || cfg.Multicast.LeaveDelay != 5*time.Second ||
		cfg.Multicast.MaxQueryDelay != 2*time.Second || cfg.Multicast.SendLeave {
		t.Fatalf("unexpected multicast durations: %+v", cfg.Multicast)
	}
	if cfg.Multicast.BufferSize != 128 || cfg.Multicast.ReadBufferBytes != 1048576 {
		t.Fatalf("unexpected multicast sizes: %+v", cfg.Multicast)
	}
	if cfg.Multicast.ReportMode != ReportModeAuth {
		t.Fatalf("unexpected report mode: %q", cfg.Multicast.ReportMode)
	}
	if cfg.HTTP.Listen != "10.244.215.4:80" || cfg.HTTP.MaxClients != 8 || cfg.HTTP.EnableStatus || cfg.HTTP.StatusInterval != 2*time.Second {
		t.Fatalf("unexpected http config: %+v", cfg.HTTP)
	}
}

func TestLoadDefaultsAndEnvOverride(t *testing.T) {
	p := writeTempConfig(t, `
auth:
  interface: eth-auth
multicast:
  interface: eth-mc
`)
	t.Setenv("IPTV_PROXY_HTTP_LISTEN", "127.0.0.1:18080")
	cfg, err := Load(p, "")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Auth.Mode != "dhcp" || !cfg.Auth.StaticApply || cfg.Auth.StaticPrefix != 24 {
		t.Fatalf("unexpected auth defaults: %+v", cfg.Auth)
	}
	if cfg.Auth.DHCP.RetryInterval != 5*time.Second || cfg.Auth.DHCP.Hostname != "iptv-proxy" {
		t.Fatalf("unexpected dhcp defaults: %+v", cfg.Auth.DHCP)
	}
	if cfg.Multicast.ReportInterval != 30*time.Second || cfg.Multicast.LeaveDelay != 2*time.Second ||
		!cfg.Multicast.SendLeave || cfg.Multicast.ReportMode != ReportModeBoth || cfg.Multicast.BufferSize != 256 || cfg.Multicast.MaxQueryDelay != 5*time.Second {
		t.Fatalf("unexpected multicast defaults: %+v", cfg.Multicast)
	}
	if cfg.HTTP.Listen != "127.0.0.1:18080" || cfg.HTTP.ContentType != "video/mpeg" || cfg.HTTP.MaxClients != 32 || !cfg.HTTP.EnableStatus || cfg.HTTP.StatusInterval != time.Second {
		t.Fatalf("unexpected http defaults/override: %+v", cfg.HTTP)
	}

	cfg2, err := Load(p, "trace")
	if err != nil {
		t.Fatalf("Load override: %v", err)
	}
	if cfg2.Log.Level != "trace" {
		t.Fatalf("log override failed: %q", cfg2.Log.Level)
	}
}

func TestLoadAllFromEnvironmentOnly(t *testing.T) {
	env := map[string]string{
		"IPTV_PROXY_LOG_LEVEL":                   "debug",
		"IPTV_PROXY_AUTH_INTERFACE":              "env-auth",
		"IPTV_PROXY_AUTH_MAC":                    "26:e3:48:e1:83:dd",
		"IPTV_PROXY_AUTH_MODE":                   "static",
		"IPTV_PROXY_AUTH_STATIC_IP":              "10.242.65.102/17",
		"IPTV_PROXY_AUTH_STATIC_PREFIX":          "17",
		"IPTV_PROXY_AUTH_STATIC_APPLY":           "false",
		"IPTV_PROXY_AUTH_DHCP_HOSTNAME":          "env-host",
		"IPTV_PROXY_AUTH_DHCP_VENDOR_CLASS":      "env-vendor",
		"IPTV_PROXY_AUTH_DHCP_RETRY_INTERVAL":    "7s",
		"IPTV_PROXY_AUTH_DHCP_RELEASE_ON_EXIT":   "true",
		"IPTV_PROXY_MULTICAST_INTERFACE":         "env-mc",
		"IPTV_PROXY_MULTICAST_SOURCE_MAC":        "02:00:00:00:00:01",
		"IPTV_PROXY_MULTICAST_REPORT_INTERVAL":   "40s",
		"IPTV_PROXY_MULTICAST_LEAVE_DELAY":       "3s",
		"IPTV_PROXY_MULTICAST_MAX_QUERY_DELAY":   "4s",
		"IPTV_PROXY_MULTICAST_SEND_LEAVE":        "false",
		"IPTV_PROXY_MULTICAST_REPORT_MODE":       "multicast",
		"IPTV_PROXY_MULTICAST_BUFFER_SIZE":       "64",
		"IPTV_PROXY_MULTICAST_READ_BUFFER_BYTES": "2048",
		"IPTV_PROXY_HTTP_LISTEN":                 "127.0.0.1:9999",
		"IPTV_PROXY_HTTP_CONTENT_TYPE":           "application/octet-stream",
		"IPTV_PROXY_HTTP_MAX_CLIENTS":            "12",
		"IPTV_PROXY_HTTP_ENABLE_STATUS":          "false",
		"IPTV_PROXY_HTTP_STATUS_INTERVAL":        "3s",
	}
	for k, v := range env {
		t.Setenv(k, v)
	}
	cfg, err := Load("", "")
	if err != nil {
		t.Fatalf("Load(env only): %v", err)
	}
	if cfg.Log.Level != "debug" || cfg.Auth.Interface != "env-auth" || cfg.Auth.MAC != "26:e3:48:e1:83:dd" {
		t.Fatalf("unexpected log/auth env values: %+v %+v", cfg.Log, cfg.Auth)
	}
	if cfg.Auth.Mode != "static" || cfg.Auth.StaticIP != "10.242.65.102/17" || cfg.Auth.StaticPrefix != 17 || cfg.Auth.StaticApply {
		t.Fatalf("unexpected static env values: %+v", cfg.Auth)
	}
	if cfg.Auth.DHCP.Hostname != "env-host" || cfg.Auth.DHCP.VendorClass != "env-vendor" ||
		cfg.Auth.DHCP.RetryInterval != 7*time.Second || !cfg.Auth.DHCP.ReleaseOnExit {
		t.Fatalf("unexpected dhcp env values: %+v", cfg.Auth.DHCP)
	}
	if cfg.Multicast.Interface != "env-mc" || cfg.Multicast.SourceMAC != "02:00:00:00:00:01" ||
		cfg.Multicast.ReportInterval != 40*time.Second || cfg.Multicast.LeaveDelay != 3*time.Second ||
		cfg.Multicast.MaxQueryDelay != 4*time.Second || cfg.Multicast.SendLeave ||
		cfg.Multicast.ReportMode != ReportModeMulticast || cfg.Multicast.BufferSize != 64 || cfg.Multicast.ReadBufferBytes != 2048 {
		t.Fatalf("unexpected multicast env values: %+v", cfg.Multicast)
	}
	if cfg.HTTP.Listen != "127.0.0.1:9999" || cfg.HTTP.ContentType != "application/octet-stream" ||
		cfg.HTTP.MaxClients != 12 || cfg.HTTP.EnableStatus || cfg.HTTP.StatusInterval != 3*time.Second {
		t.Fatalf("unexpected http env values: %+v", cfg.HTTP)
	}
}

func TestEnvOverridesFile(t *testing.T) {
	p := writeTempConfig(t, `
log:
  level: info
auth:
  interface: file-auth
  mode: dhcp
multicast:
  interface: file-mc
http:
  listen: 127.0.0.1:4022
  status_interval: 5s
`)
	t.Setenv("IPTV_PROXY_LOG_LEVEL", "trace")
	t.Setenv("IPTV_PROXY_AUTH_INTERFACE", "env-auth")
	t.Setenv("IPTV_PROXY_MULTICAST_INTERFACE", "env-mc")
	t.Setenv("IPTV_PROXY_HTTP_LISTEN", "127.0.0.1:18080")
	t.Setenv("IPTV_PROXY_HTTP_STATUS_INTERVAL", "250ms")
	cfg, err := Load(p, "")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Log.Level != "trace" || cfg.Auth.Interface != "env-auth" || cfg.Multicast.Interface != "env-mc" ||
		cfg.HTTP.Listen != "127.0.0.1:18080" || cfg.HTTP.StatusInterval != 250*time.Millisecond {
		t.Fatalf("env did not override file: %+v", cfg)
	}
	if cfg.Auth.Mode != "dhcp" {
		t.Fatalf("file value should remain: %+v", cfg.Auth)
	}
}

func TestExampleConfigLoads(t *testing.T) {
	cfg, err := Load(filepath.Join("..", "..", "configs", "config.example.yaml"), "")
	if err != nil {
		t.Fatalf("Load example config: %v", err)
	}
	if cfg.Auth.Interface != "eth-auth" || cfg.Multicast.Interface != "eth-mc" || cfg.Auth.Mode != "dhcp" {
		t.Fatalf("unexpected example config: %+v", cfg)
	}
}

func TestLoadAuthInterfaceOptionalFallback(t *testing.T) {
	p := writeTempConfig(t, `
multicast:
  interface: eth-mc
  report_mode: AUTH
`)
	cfg, err := Load(p, "")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Auth.Interface != "" {
		t.Fatalf("auth.interface should remain unset, got %q", cfg.Auth.Interface)
	}
	if got := cfg.EffectiveAuthInterface(); got != "eth-mc" {
		t.Fatalf("EffectiveAuthInterface() = %q, want eth-mc", got)
	}
	if cfg.Multicast.ReportMode != ReportModeAuth {
		t.Fatalf("report_mode = %q, want auth", cfg.Multicast.ReportMode)
	}
}

func TestReportInterfaces(t *testing.T) {
	cases := []struct {
		name      string
		authIface string
		mcIface   string
		mode      string
		want      []string
	}{
		{"both different", "eth-auth", "eth-mc", ReportModeBoth, []string{"eth-mc", "eth-auth"}},
		{"both same explicit", "eth-mc", "eth-mc", ReportModeBoth, []string{"eth-mc"}},
		{"both same fallback", "", "eth-mc", ReportModeBoth, []string{"eth-mc"}},
		{"multicast only", "eth-auth", "eth-mc", ReportModeMulticast, []string{"eth-mc"}},
		{"auth only", "eth-auth", "eth-mc", ReportModeAuth, []string{"eth-auth"}},
		{"auth only same fallback", "", "eth-mc", ReportModeAuth, []string{"eth-mc"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := Default()
			c.Auth.Interface = tc.authIface
			c.Multicast.Interface = tc.mcIface
			c.Multicast.ReportMode = tc.mode
			got := c.ReportInterfaces()
			if len(got) != len(tc.want) {
				t.Fatalf("ReportInterfaces() = %v, want %v", got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Fatalf("ReportInterfaces() = %v, want %v", got, tc.want)
				}
			}
		})
	}
}

func TestValidateAndStaticAddress(t *testing.T) {
	valid := Default()
	valid.Auth.Interface = "eth-auth"
	valid.Multicast.Interface = "eth-mc"
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}

	cases := []struct {
		name   string
		mutate func(*Config)
	}{
		{"missing mc iface", func(c *Config) { c.Multicast.Interface = "" }},
		{"bad report mode", func(c *Config) { c.Multicast.ReportMode = "all" }},
		{"empty report mode", func(c *Config) { c.Multicast.ReportMode = "" }},
		{"bad mode", func(c *Config) { c.Auth.Mode = "dhcpd" }},
		{"static missing ip", func(c *Config) { c.Auth.Mode = "static" }},
		{"static bad ip", func(c *Config) { c.Auth.Mode = "static"; c.Auth.StaticIP = "999.1.1.1" }},
		{"bad source mac", func(c *Config) { c.Multicast.SourceMAC = "zz:zz" }},
		{"bad listen", func(c *Config) { c.HTTP.Listen = "bad-listen" }},
		{"bad listen port", func(c *Config) { c.HTTP.Listen = "127.0.0.1:99999" }},
		{"zero report interval", func(c *Config) { c.Multicast.ReportInterval = 0 }},
		{"small buffer", func(c *Config) { c.Multicast.BufferSize = 1 }},
		{"bad retry interval", func(c *Config) { c.Auth.DHCP.RetryInterval = 0 }},
		{"bad status interval", func(c *Config) { c.HTTP.StatusInterval = 0 }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := Default()
			c.Auth.Interface = "eth-auth"
			c.Multicast.Interface = "eth-mc"
			tc.mutate(&c)
			if err := c.Validate(); err == nil {
				t.Fatalf("expected validation error for %s", tc.name)
			}
		})
	}

	// auth.interface is optional and falls back to multicast.interface.
	noAuth := Default()
	noAuth.Multicast.Interface = "eth-mc"
	if err := noAuth.Validate(); err != nil {
		t.Fatalf("config without auth.interface rejected: %v", err)
	}
	if got := noAuth.EffectiveAuthInterface(); got != "eth-mc" {
		t.Fatalf("EffectiveAuthInterface() = %q, want eth-mc", got)
	}

	// CIDR form and prefix form
	a := AuthConfig{Mode: "static", StaticIP: "10.242.65.102/17", StaticPrefix: 24}
	ip, mask, err := a.StaticAddress()
	if err != nil || ip.String() != "10.242.65.102" || mask.String() != "ffff8000" {
		t.Fatalf("StaticAddress(CIDR) = %v %v err=%v", ip, mask, err)
	}
	a = AuthConfig{Mode: "static", StaticIP: "10.242.65.102", StaticPrefix: 17}
	ip, mask, err = a.StaticAddress()
	if err != nil || ip.String() != "10.242.65.102" || mask.String() != "ffff8000" {
		t.Fatalf("StaticAddress(prefix) = %v %v err=%v", ip, mask, err)
	}
}
