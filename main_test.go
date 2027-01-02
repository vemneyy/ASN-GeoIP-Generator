package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vemneyy/ASN-GeoIP-Generator/proto/geoip"
)

const registry = `nro|*|asn|*|3|summary
nro|*|ipv4|*|3|summary
nro|*|ipv6|*|4|summary
ripencc|RU|asn|1|1|20260101|allocated
ripencc|BY|asn|2|1|20260101|allocated
ripencc|KZ|asn|3|1|20260101|allocated
arin|RU|ipv4|192.0.2.0|256|20260101|allocated
arin|BY|ipv4|198.51.100.0|256|20260101|allocated
arin|KZ|ipv4|203.0.113.0|256|20260101|allocated
arin|EU|ipv6|2001:db8::|48|20260101|assigned
arin|AP|ipv6|2001:db8:1::|48|20260101|assigned
arin|US|ipv6|2001:db8:2::|48|20260101|assigned
arin|ZZ|ipv6|2001:db8:3::|48|20260101|assigned
`

func TestRegistryGroups(t *testing.T) {
	t.Setenv("ASN_SNAPSHOT_DIR", t.TempDir())
	asns := map[string][]*geoip.CIDR{"AS1": {{}}, "AS2": {{}}, "AS3": {{}}}
	for _, tc := range []struct{ name, body, missing string }{
		{"success", registry, ""},
		{"truncated", strings.Replace(registry, "|4|summary", "|5|summary", 1), "incomplete NRO ipv6"},
		{"no country", strings.Replace(registry, "RU|asn", "US|asn", 1), "AS-RU"},
		{"no organisation", strings.Replace(registry, "RU|ipv4", "US|ipv4", 1), "ORGS-RU"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				switch calls {
				case 1:
					w.WriteHeader(404)
				case 2:
					w.WriteHeader(500)
				default:
					fmt.Fprint(w, tc.body)
				}
			}))
			defer srv.Close()
			var delays []time.Duration
			groups, err := registryGroups(asns, srv.URL, func(d time.Duration) { delays = append(delays, d/time.Second) })
			if tc.missing != "" {
				if err == nil || !strings.Contains(err.Error(), tc.missing) || groups != nil || ((tc.name == "truncated" && calls != 5) || (tc.name != "truncated" && calls != 3)) {
					t.Fatalf("calls %d delays %v error %v", calls, delays, err)
				}
				return
			}
			if err != nil || calls != 3 || !slices.Equal(delays, []time.Duration{10, 20}) {
				t.Fatalf("calls %d delays %v error %v", calls, delays, err)
			}
			for _, tag := range []string{"ORGS-EU", "ORGS-AP", "ORGS-US", "AS-RU", "ORGS-RU"} {
				if len(groups[tag]) != 1 {
					t.Errorf("unexpected group %s", tag)
				}
			}
			if _, ok := groups["ORGS-ZZ"]; ok {
				t.Error("included unknown region")
			}
		})
	}
}

func TestPersistentRIPEFailure(t *testing.T) {
	t.Setenv("ASN_SNAPSHOT_DIR", t.TempDir())
	for _, status := range []int{404, 429, 500, 503} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) }))
			defer srv.Close()
			waits := 0
			groups, err := registryGroups(nil, srv.URL, func(time.Duration) { waits++ })
			if groups != nil || err == nil || waits != 4 || !strings.Contains(err.Error(), fmt.Sprintf("status %d", status)) {
				t.Fatalf("waits %d, error %v", waits, err)
			}
		})
	}
}
