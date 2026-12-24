package config

import (
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/viper"
)

// EnvPrefix is the prefix for environment-variable configuration overrides.
// Dot-separated keys map to uppercase underscore-separated names, e.g.
// auth.dhcp.retry_interval -> IPTV_PROXY_AUTH_DHCP_RETRY_INTERVAL.
const EnvPrefix = "IPTV_PROXY"

// Config is the complete application configuration.
type Config struct {
	Log       LogConfig       `yaml:"log"`
	Auth      AuthConfig      `yaml:"auth"`
	Multicast MulticastConfig `yaml:"multicast"`
	HTTP      HTTPConfig      `yaml:"http"`
}

type LogConfig struct {
	Level string `yaml:"level"`
}

type AuthConfig struct {
	Interface    string     `yaml:"interface"`
	MAC          string     `yaml:"mac"`
	Mode         string     `yaml:"mode"`
	StaticIP     string     `yaml:"static_ip"`
	StaticPrefix int        `yaml:"static_prefix"`
	StaticApply  bool       `yaml:"static_apply"`
	DHCP         DHCPConfig `yaml:"dhcp"`
}

type DHCPConfig struct {
	Hostname      string        `yaml:"hostname"`
	VendorClass   string        `yaml:"vendor_class"`
	RetryInterval time.Duration `yaml:"retry_interval"`
	ReleaseOnExit bool          `yaml:"release_on_exit"`
}

// Report modes for multicast.report_mode.
const (
	ReportModeMulticast = "multicast"
	ReportModeAuth      = "auth"
	ReportModeBoth      = "both"
)

type MulticastConfig struct {
	Interface       string        `yaml:"interface"`
	SourceMAC       string        `yaml:"source_mac"`
	ReportInterval  time.Duration `yaml:"report_interval"`
	LeaveDelay      time.Duration `yaml:"leave_delay"`
	MaxQueryDelay   time.Duration `yaml:"max_query_delay"`
	SendLeave       bool          `yaml:"send_leave"`
	ReportMode      string        `yaml:"report_mode"`
	BufferSize      int           `yaml:"buffer_size"`
	ReadBufferBytes int           `yaml:"read_buffer_bytes"`
}

type HTTPConfig struct {
	Listen         string        `yaml:"listen"`
	ContentType    string        `yaml:"content_type"`
	MaxClients     int           `yaml:"max_clients"`
	EnableStatus   bool          `yaml:"enable_status"`
	StatusInterval time.Duration `yaml:"status_interval"`
}

// Default returns a Config with all default values set.
func Default() Config {
	return Config{
		Log: LogConfig{Level: "info"},
		Auth: AuthConfig{
			Mode:         "dhcp",
			StaticPrefix: 24,
			StaticApply:  true,
			DHCP: DHCPConfig{
				Hostname:      "iptv-proxy",
				RetryInterval: 5 * time.Second,
			},
		},
		Multicast: MulticastConfig{
			ReportInterval:  30 * time.Second,
			LeaveDelay:      2 * time.Second,
			MaxQueryDelay:   5 * time.Second,
			SendLeave:       true,
			ReportMode:      ReportModeBoth,
			BufferSize:      256,
			ReadBufferBytes: 4 << 20,
		},
		HTTP: HTTPConfig{
			Listen:         "0.0.0.0:4022",
			ContentType:    "video/mpeg",
			MaxClients:     32,
			EnableStatus:   true,
			StatusInterval: time.Second,
		},
	}
}

// Load reads configuration from a YAML file and IPTV_PROXY_* environment variables.
func Load(path string, logLevelOverride string) (*Config, error) {
	v := viper.New()
	setDefaults(v)
	v.SetEnvPrefix(EnvPrefix)
	v.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
	v.AutomaticEnv()
	if path != "" {
		v.SetConfigFile(path)
		if err := v.ReadInConfig(); err != nil {
			return nil, fmt.Errorf("read config %q: %w", path, err)
		}
	}
	cfg := Default()
	cfg.Log.Level = v.GetString("log.level")
	if logLevelOverride != "" {
		cfg.Log.Level = logLevelOverride
	}
	cfg.Auth.Interface = strings.TrimSpace(v.GetString("auth.interface"))
	cfg.Auth.MAC = strings.TrimSpace(v.GetString("auth.mac"))
	cfg.Auth.Mode = strings.ToLower(strings.TrimSpace(v.GetString("auth.mode")))
	cfg.Auth.StaticIP = strings.TrimSpace(v.GetString("auth.static_ip"))
	cfg.Auth.StaticPrefix = v.GetInt("auth.static_prefix")
	cfg.Auth.StaticApply = v.GetBool("auth.static_apply")
	cfg.Auth.DHCP.Hostname = strings.TrimSpace(v.GetString("auth.dhcp.hostname"))
	cfg.Auth.DHCP.VendorClass = strings.TrimSpace(v.GetString("auth.dhcp.vendor_class"))
	cfg.Auth.DHCP.RetryInterval = v.GetDuration("auth.dhcp.retry_interval")
	cfg.Auth.DHCP.ReleaseOnExit = v.GetBool("auth.dhcp.release_on_exit")

	cfg.Multicast.Interface = strings.TrimSpace(v.GetString("multicast.interface"))
	cfg.Multicast.SourceMAC = strings.TrimSpace(v.GetString("multicast.source_mac"))
	cfg.Multicast.ReportInterval = v.GetDuration("multicast.report_interval")
	cfg.Multicast.LeaveDelay = v.GetDuration("multicast.leave_delay")
	cfg.Multicast.MaxQueryDelay = v.GetDuration("multicast.max_query_delay")
	cfg.Multicast.SendLeave = v.GetBool("multicast.send_leave")
	cfg.Multicast.ReportMode = strings.ToLower(strings.TrimSpace(v.GetString("multicast.report_mode")))
	cfg.Multicast.BufferSize = v.GetInt("multicast.buffer_size")
	cfg.Multicast.ReadBufferBytes = v.GetInt("multicast.read_buffer_bytes")

	cfg.HTTP.Listen = strings.TrimSpace(v.GetString("http.listen"))
	cfg.HTTP.ContentType = strings.TrimSpace(v.GetString("http.content_type"))
	cfg.HTTP.MaxClients = v.GetInt("http.max_clients")
	cfg.HTTP.EnableStatus = v.GetBool("http.enable_status")
	cfg.HTTP.StatusInterval = v.GetDuration("http.status_interval")

	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return &cfg, nil
}

func setDefaults(v *viper.Viper) {
	d := Default()
	v.SetDefault("log.level", d.Log.Level)
	v.SetDefault("auth.interface", d.Auth.Interface)
	v.SetDefault("auth.mac", d.Auth.MAC)
	v.SetDefault("auth.mode", d.Auth.Mode)
	v.SetDefault("auth.static_ip", d.Auth.StaticIP)
	v.SetDefault("auth.static_prefix", d.Auth.StaticPrefix)
	v.SetDefault("auth.static_apply", d.Auth.StaticApply)
	v.SetDefault("auth.dhcp.hostname", d.Auth.DHCP.Hostname)
	v.SetDefault("auth.dhcp.vendor_class", d.Auth.DHCP.VendorClass)
	v.SetDefault("auth.dhcp.retry_interval", d.Auth.DHCP.RetryInterval)
	v.SetDefault("auth.dhcp.release_on_exit", d.Auth.DHCP.ReleaseOnExit)
	v.SetDefault("multicast.interface", d.Multicast.Interface)
	v.SetDefault("multicast.source_mac", d.Multicast.SourceMAC)
	v.SetDefault("multicast.report_interval", d.Multicast.ReportInterval)
	v.SetDefault("multicast.leave_delay", d.Multicast.LeaveDelay)
	v.SetDefault("multicast.max_query_delay", d.Multicast.MaxQueryDelay)
	v.SetDefault("multicast.send_leave", d.Multicast.SendLeave)
	v.SetDefault("multicast.report_mode", d.Multicast.ReportMode)
	v.SetDefault("multicast.buffer_size", d.Multicast.BufferSize)
	v.SetDefault("multicast.read_buffer_bytes", d.Multicast.ReadBufferBytes)
	v.SetDefault("http.listen", d.HTTP.Listen)
	v.SetDefault("http.content_type", d.HTTP.ContentType)
	v.SetDefault("http.max_clients", d.HTTP.MaxClients)
	v.SetDefault("http.enable_status", d.HTTP.EnableStatus)
	v.SetDefault("http.status_interval", d.HTTP.StatusInterval)
}

// Validate checks configuration consistency.
func (c *Config) Validate() error {
	if c.Log.Level == "" {
		return fmt.Errorf("log.level must not be empty")
	}
	if c.Auth.MAC != "" {
		if _, err := net.ParseMAC(c.Auth.MAC); err != nil {
			return fmt.Errorf("auth.mac: %w", err)
		}
	}
	switch c.Auth.Mode {
	case "dhcp":
		if c.Auth.DHCP.RetryInterval <= 0 {
			return fmt.Errorf("auth.dhcp.retry_interval must be > 0")
		}
	case "static":
		if _, _, err := c.Auth.StaticAddress(); err != nil {
			return fmt.Errorf("auth.static_ip: %w", err)
		}
	default:
		return fmt.Errorf("auth.mode must be dhcp or static, got %q", c.Auth.Mode)
	}
	if c.Multicast.Interface == "" {
		return fmt.Errorf("multicast.interface is required")
	}
	if c.Multicast.SourceMAC != "" {
		if _, err := net.ParseMAC(c.Multicast.SourceMAC); err != nil {
			return fmt.Errorf("multicast.source_mac: %w", err)
		}
	}
	if c.Multicast.ReportInterval <= 0 {
		return fmt.Errorf("multicast.report_interval must be > 0")
	}
	if c.Multicast.LeaveDelay < 0 {
		return fmt.Errorf("multicast.leave_delay must be >= 0")
	}
	if c.Multicast.MaxQueryDelay < 0 {
		return fmt.Errorf("multicast.max_query_delay must be >= 0")
	}
	switch c.Multicast.ReportMode {
	case ReportModeMulticast, ReportModeAuth, ReportModeBoth:
	default:
		return fmt.Errorf("multicast.report_mode must be multicast, auth or both, got %q", c.Multicast.ReportMode)
	}
	if c.Multicast.BufferSize < 8 {
		return fmt.Errorf("multicast.buffer_size must be >= 8")
	}
	if c.Multicast.ReadBufferBytes < 0 {
		return fmt.Errorf("multicast.read_buffer_bytes must be >= 0")
	}
	host, port, err := net.SplitHostPort(c.HTTP.Listen)
	if err != nil {
		return fmt.Errorf("http.listen %q: %w", c.HTTP.Listen, err)
	}
	if host != "" && net.ParseIP(host) == nil {
		return fmt.Errorf("http.listen host %q is not an IP address", host)
	}
	p, err := strconv.Atoi(port)
	if err != nil || p < 1 || p > 65535 {
		return fmt.Errorf("http.listen port %q is invalid", port)
	}
	if c.HTTP.ContentType == "" {
		return fmt.Errorf("http.content_type must not be empty")
	}
	if c.HTTP.MaxClients < 0 {
		return fmt.Errorf("http.max_clients must be >= 0")
	}
	if c.HTTP.StatusInterval <= 0 {
		return fmt.Errorf("http.status_interval must be > 0")
	}
	return nil
}

// EffectiveAuthInterface returns auth.interface, falling back to multicast.interface when unset.
func (c *Config) EffectiveAuthInterface() string {
	if c.Auth.Interface != "" {
		return c.Auth.Interface
	}
	return c.Multicast.Interface
}

// ReportInterfaces returns the ordered, deduplicated interfaces on which IGMP reports and leaves are sent.
func (c *Config) ReportInterfaces() []string {
	mc := c.Multicast.Interface
	auth := c.EffectiveAuthInterface()
	var out []string
	add := func(iface string) {
		if iface == "" || slices.Contains(out, iface) {
			return
		}
		out = append(out, iface)
	}
	switch c.Multicast.ReportMode {
	case ReportModeAuth:
		add(auth)
	case ReportModeBoth:
		add(mc)
		add(auth)
	default:
		add(mc)
	}
	return out
}

// StaticAddress parses the configured static IPv4 address and returns it with its mask.
func (a AuthConfig) StaticAddress() (net.IP, net.IPMask, error) {
	s := strings.TrimSpace(a.StaticIP)
	if s == "" {
		return nil, nil, fmt.Errorf("static ip is required in static mode")
	}
	if strings.Contains(s, "/") {
		ip, ipNet, err := net.ParseCIDR(s)
		if err != nil {
			return nil, nil, err
		}
		v4 := ip.To4()
		if v4 == nil {
			return nil, nil, fmt.Errorf("only ipv4 is supported")
		}
		return v4, ipNet.Mask, nil
	}
	ip := net.ParseIP(s)
	if ip == nil {
		return nil, nil, fmt.Errorf("invalid ip address %q", s)
	}
	v4 := ip.To4()
	if v4 == nil {
		return nil, nil, fmt.Errorf("only ipv4 is supported")
	}
	if a.StaticPrefix < 0 || a.StaticPrefix > 32 {
		return nil, nil, fmt.Errorf("invalid static_prefix %d", a.StaticPrefix)
	}
	mask := net.CIDRMask(a.StaticPrefix, 32)
	return v4, mask, nil
}
