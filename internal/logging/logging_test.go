package logging

import (
	"strings"
	"testing"

	"github.com/sirupsen/logrus"
)

func TestFormatFuncName(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{
			raw:  "github.com/iceking2nd/iptv-proxy/internal/dhcp.(*Client).Run",
			want: "internal.dhcp.Client.Run",
		},
		{
			raw:  "github.com/iceking2nd/iptv-proxy/internal/packet.BuildIGMPv2Frame",
			want: "internal.packet.BuildIGMPv2Frame",
		},
		{
			raw:  "github.com/iceking2nd/iptv-proxy/internal/server.(*Server).handleStream.func1",
			want: "internal.server.Server.handleStream.func1",
		},
		{
			raw:  "main.main",
			want: "main.main",
		},
	}
	for _, tc := range cases {
		if got := formatFuncName(tc.raw, modulePath); got != tc.want {
			t.Errorf("formatFuncName(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

func TestWithFuncAndSetup(t *testing.T) {
	if err := Setup("trace"); err != nil {
		t.Fatalf("Setup(trace): %v", err)
	}
	if logrus.GetLevel() != logrus.TraceLevel {
		t.Fatalf("level = %v, want trace", logrus.GetLevel())
	}
	if err := Setup("bogus"); err == nil {
		t.Fatal("expected error for invalid level")
	}
	entry := WithFunc(0)
	got, ok := entry.Data["func"].(string)
	if !ok || !strings.Contains(got, "internal.logging.TestWithFuncAndSetup") {
		t.Fatalf("func field = %q", got)
	}
	if err := Setup("info"); err != nil {
		t.Fatal(err)
	}
}
