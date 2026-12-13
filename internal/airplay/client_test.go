package airplay

import (
	"net"
	"testing"
)

func TestParseHTTPHeaderReturnsHeaders(t *testing.T) {
	header := "RTSP/1.0 200 OK\r\nAudio-Latency: 11025\r\nContent-Length: 12\r\nServer: AirTunes/220.68\r\n\r\n"

	statusCode, contentLength, headers, err := parseHTTPHeader(header)
	if err != nil {
		t.Fatalf("parseHTTPHeader: %v", err)
	}
	if statusCode != 200 {
		t.Fatalf("statusCode = %d, want 200", statusCode)
	}
	if contentLength != 12 {
		t.Fatalf("contentLength = %d, want 12", contentLength)
	}
	if got := headers["audio-latency"]; got != "11025" {
		t.Fatalf("audio-latency header = %q, want 11025", got)
	}
	if got := headers["server"]; got != "AirTunes/220.68" {
		t.Fatalf("server header = %q, want AirTunes/220.68", got)
	}
}

type remoteAddrConn struct {
	net.Conn
	remote net.Addr
}

func (c remoteAddrConn) RemoteAddr() net.Addr { return c.remote }

func TestSessionPeerHostUsesRTSPPeerAddress(t *testing.T) {
	nonTCPA, nonTCPB := net.Pipe()
	t.Cleanup(func() {
		_ = nonTCPA.Close()
		_ = nonTCPB.Close()
	})

	tests := []struct {
		name   string
		client *AirPlayClient
		want   string
	}{
		{name: "nil client", want: ""},
		{name: "no connection", client: &AirPlayClient{host: "receiver.local"}, want: "receiver.local"},
		{
			name:   "IPv4 peer",
			client: &AirPlayClient{host: "receiver.local", conn: remoteAddrConn{remote: &net.TCPAddr{IP: net.ParseIP("192.0.2.10"), Port: 7000}}},
			want:   "192.0.2.10",
		},
		{
			name:   "IPv6 peer",
			client: &AirPlayClient{host: "receiver.local", conn: remoteAddrConn{remote: &net.TCPAddr{IP: net.ParseIP("2001:db8::10"), Port: 7000}}},
			want:   "2001:db8::10",
		},
		{
			name:   "link-local peer keeps zone",
			client: &AirPlayClient{host: "receiver.local", conn: remoteAddrConn{remote: &net.TCPAddr{IP: net.ParseIP("fe80::1"), Port: 7000, Zone: "eth0"}}},
			want:   "fe80::1%eth0",
		},
		{
			name:   "IPv4 peer ignores invalid zone",
			client: &AirPlayClient{host: "receiver.local", conn: remoteAddrConn{remote: &net.TCPAddr{IP: net.ParseIP("192.0.2.10"), Port: 7000, Zone: "eth0"}}},
			want:   "192.0.2.10",
		},
		{
			name:   "empty TCP address",
			client: &AirPlayClient{host: "receiver.local", conn: remoteAddrConn{remote: &net.TCPAddr{Port: 7000}}},
			want:   "receiver.local",
		},
		{
			name:   "non-TCP connection",
			client: &AirPlayClient{host: "receiver.local", conn: nonTCPA},
			want:   "receiver.local",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := test.client.sessionPeerHost(); got != test.want {
				t.Fatalf("sessionPeerHost() = %q, want %q", got, test.want)
			}
		})
	}
}

func TestSessionPeerHostPreservesUDPFamilyAndZone(t *testing.T) {
	client := &AirPlayClient{
		host: "receiver.local",
		conn: remoteAddrConn{remote: &net.TCPAddr{
			IP: net.ParseIP("fe80::1"), Port: 7000, Zone: "eth0",
		}},
	}
	addr, err := net.ResolveUDPAddr("udp", net.JoinHostPort(client.sessionPeerHost(), "6001"))
	if err != nil {
		t.Fatalf("ResolveUDPAddr: %v", err)
	}
	if addr.IP.To4() != nil || !addr.IP.Equal(net.ParseIP("fe80::1")) || addr.Zone != "eth0" || addr.Port != 6001 {
		t.Fatalf("resolved %v, want IPv6 fe80::1%%eth0 port 6001", addr)
	}
}

func TestSupportsHDRMain10(t *testing.T) {
	for _, test := range []struct {
		name string
		info *ReceiverInfo
		want bool
	}{
		{"nil receiver", nil, false},
		{"no HDR modes", &ReceiverInfo{}, false},
		{"Main10 in supported modes", &ReceiverInfo{Displays: []DisplayInfo{{
			HDRSupportedModes: []DisplayHDRInfo{{HDRMode: "HDR10", CodecStrings: []string{"hvc1.2.4.L150.B0"}}},
		}}}, true},
		{"Main10 in HDRInfo", &ReceiverInfo{Displays: []DisplayInfo{{
			HDRInfo: DisplayHDRInfo{HDRMode: "HDR10", CodecStrings: []string{"hev1.2.4.L123.B0"}},
		}}}, true},
		{"Main profile only is SDR", &ReceiverInfo{Displays: []DisplayInfo{{
			HDRSupportedModes: []DisplayHDRInfo{{HDRMode: "SDR", CodecStrings: []string{"hvc1.1.6.L93.B0"}}},
		}}}, false},
		{"Main444 is not Main10", &ReceiverInfo{Displays: []DisplayInfo{{
			HDRSupportedModes: []DisplayHDRInfo{{HDRMode: "HDR", CodecStrings: []string{"hvc1.4.10.L120.B0"}}},
		}}}, false},
		{"tier bit does not fake profile 2", &ReceiverInfo{Displays: []DisplayInfo{{
			HDRSupportedModes: []DisplayHDRInfo{{HDRMode: "HDR", CodecStrings: []string{"hvc1.33.4.L150.B0"}}},
		}}}, false},
		{"non-HEVC entries ignored", &ReceiverInfo{Displays: []DisplayInfo{{
			HDRSupportedModes: []DisplayHDRInfo{{HDRMode: "HDR", CodecStrings: []string{"avc1.640028", "hvc1.2.4.L150.B0"}}},
		}}}, true},
		{"LG style: HDR10 type without codec strings", &ReceiverInfo{Displays: []DisplayInfo{{
			HDRInfo:           DisplayHDRInfo{Type: 2, HDRMode: "HDR10"},
			HDRSupportedModes: []DisplayHDRInfo{{Type: 0, HDRMode: "SDR"}, {Type: 2, HDRMode: "HDR10"}, {Type: 4, HDRMode: "HLG"}},
		}}}, true},
		{"SDR-only modes without codec strings", &ReceiverInfo{Displays: []DisplayInfo{{
			HDRSupportedModes: []DisplayHDRInfo{{Type: 0, HDRMode: "SDR"}},
		}}}, false},
		{"codec strings present but Main only overrides HDR10 name", &ReceiverInfo{Displays: []DisplayInfo{{
			HDRSupportedModes: []DisplayHDRInfo{{Type: 2, HDRMode: "HDR10", CodecStrings: []string{"hvc1.1.6.L93.B0"}}},
		}}}, false},
		{"second display can carry it", &ReceiverInfo{Displays: []DisplayInfo{
			{WidthPixels: 1920},
			{HDRSupportedModes: []DisplayHDRInfo{{HDRMode: "HLG", CodecStrings: []string{"hvc1.2.4.L120.B0"}}}},
		}}, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := test.info.SupportsHDRMain10(); got != test.want {
				t.Fatalf("SupportsHDRMain10() = %t, want %t", got, test.want)
			}
		})
	}
}
