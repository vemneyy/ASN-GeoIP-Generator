package main

import (
	"compress/gzip"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/vemneyy/ASN-GeoIP-Generator/proto/geoip"
	"go4.org/netipx"
)

func TestNestedRegistrations(t *testing.T) {
	for _, tc := range []struct {
		kind, scope, body string
		want              map[string]string
	}{
		{"inetnum", "185.148.104.0/22", `inetnum: 185.148.107.0 - 185.148.107.255
country: NL

inetnum: 185.148.100.0 - 185.148.111.255
country: RU

inetnum: 185.148.107.25 - 185.148.107.50
country: AE

inetnum: 185.148.105.0 - 185.148.105.255
country: RU
country: NL
`, map[string]string{"185.148.103.1": "", "185.148.104.0": "RU", "185.148.105.1": "", "185.148.106.255": "RU", "185.148.107.0": "NL", "185.148.107.25": "AE", "185.148.107.51": "NL", "185.148.107.255": "NL", "185.148.108.0": ""}},
		{"inet6num", "2001:db8::/32", `inet6num: 2001:db8::/32
country: RU

inet6num: 2001:db8::/48
country: KZ

inet6num: 2001:db8::/128
country: NL
`, map[string]string{"2001:db8::": "NL", "2001:db8::1": "KZ", "2001:db8:1::": "RU"}},
	} {
		rows, err := parseAssignments(strings.NewReader(tc.body), tc.kind)
		if err != nil {
			t.Fatal(err)
		}
		var b netipx.IPSetBuilder
		b.AddPrefix(netip.MustParsePrefix(tc.scope))
		scope, _ := b.IPSet()
		got, err := resolveAssignments(rows, scope)
		if err != nil {
			t.Fatal(err)
		}
		for ip, want := range tc.want {
			var found string
			for cc, list := range got {
				if matches(list, ip) > 0 {
					found += cc
				}
			}
			if found != want {
				t.Errorf("%s: got %q want %q", ip, found, want)
			}
		}
	}
}

func TestOverlappingAPNICAssignments(t *testing.T) {
	const dump = `inetnum: 8.208.0.0 - 8.223.255.255
country: SG

inetnum: 8.209.0.0 - 8.209.31.255
country: RU

inetnum: 8.209.31.250 - 8.209.32.3
country: CN
`
	rows, err := parseAssignments(strings.NewReader(dump), "inetnum")
	if err != nil {
		t.Fatal(err)
	}
	var builder netipx.IPSetBuilder
	builder.AddPrefix(netip.MustParsePrefix("8.208.0.0/12"))
	scope, err := builder.IPSet()
	if err != nil {
		t.Fatal(err)
	}
	groups, err := resolveAssignments(rows, scope)
	if err != nil {
		t.Fatal(err)
	}
	for addr, country := range map[string]string{
		"8.209.0.0": "RU", "8.209.31.249": "RU", "8.209.31.250": "CN",
		"8.209.32.3": "CN", "8.209.32.4": "SG",
	} {
		for code, group := range groups {
			if (matches(group, addr) > 0) != (code == country) {
				t.Errorf("%s country mismatch in %s, want %s", addr, code, country)
			}
		}
	}
}

func TestWhoisSkipKeepsNROForFailedFamily(t *testing.T) {
	t.Setenv("ASN_SNAPSHOT_DIR", t.TempDir())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/inetnum.gz" {
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		gz := gzip.NewWriter(w)
		fmt.Fprintln(gz, "inetnum: 192.0.2.0 - 192.0.2.255\ncountry: NL")
		gz.Close()
	}))
	defer srv.Close()

	v4, ok := parseDelegatedRange("ipv4", "192.0.2.0", "256")
	if !ok {
		t.Fatal("invalid IPv4 fixture")
	}
	v6, ok := parseDelegatedRange("ipv6", "2001:db8::", "32")
	if !ok {
		t.Fatal("invalid IPv6 fixture")
	}
	groups := make(map[string][]*geoip.CIDR)
	if err := addAssignments(groups, map[string][]ipRange{"RU": {v4, v6}}, srv.URL+"/", func(time.Duration) {}); err != nil {
		t.Fatal(err)
	}
	if matches(groups["ORGS-NL"], "192.0.2.1") != 1 ||
		matches(groups["ORGS-RU"], "192.0.2.1") != 0 ||
		matches(groups["ORGS-RU"], "2001:db8::1") != 1 {
		t.Fatal("expected WHOIS IPv4 and NRO IPv6")
	}
}
