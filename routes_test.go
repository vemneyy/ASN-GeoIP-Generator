package main

import (
	"net/netip"
	"strings"
	"testing"

	"github.com/vemneyy/ASN-GeoIP-Generator/proto/geoip"
)

func matches(list []*geoip.CIDR, addr string) int {
	count := 0
	for _, c := range list {
		a, _ := netip.AddrFromSlice(c.Ip)
		if netip.PrefixFrom(a, int(c.Prefix)).Contains(netip.MustParseAddr(addr)) {
			count++
		}
	}
	return count
}

func TestLongestPrefixAndOrigins(t *testing.T) {
	data := map[string][]*geoip.CIDR{}
	for v, dump := range map[int]string{
		4: `% test
1 0.0.0.0/0 5
{2,3} 10.0.1.0/24 5
2 10.0.1.0/24 1
5 10.0.1.0/24 1
4 10.0.1.1/32 2
1 10.0.0.0/16 1
6 10.0.0.0/24 1`,
		6: `1 2001:db8::/32 1
2 2001:db8::/64 1
4 2001:db8::1/128 1`,
	} {
		rows, err := readRoutes(strings.NewReader(dump), v)
		if err != nil {
			t.Fatal(err)
		}
		resolve(rows, data)
	}
	for ip, want := range map[string]string{"10.0.0.1": "6", "10.0.1.1": "4", "10.0.1.2": "235", "10.0.2.1": "1", "11.0.0.1": "", "2001:db8::1": "4", "2001:db8::2": "2", "2001:db8:1::": "1"} {
		got := ""
		for _, n := range "123456" {
			got += strings.Repeat(string(n), matches(data["AS"+string(n)], ip))
		}
		if got != want {
			t.Errorf("%s origins %s, want %s", ip, got, want)
		}
	}
}

func TestUnionAndPrivate(t *testing.T) {
	p := func(s string) *geoip.CIDR { return cidr(netip.MustParsePrefix(s)) }
	g := map[string][]*geoip.CIDR{
		"AS-RU":   {p("10.0.0.0/25")},
		"ORGS-RU": {p("10.0.0.0/26"), p("10.0.0.128/25")},
		"AS-AP":   {p("2001:db8::/32")},
		"ORGS-EU": {p("192.0.2.0/24")},
	}
	addUnions(g)
	if len(g["ALL-RU"]) != 1 || g["ALL-RU"][0].Prefix != 24 || len(g["ALL-AP"]) != 1 || len(g["ALL-EU"]) != 1 {
		t.Fatal(g)
	}
	for _, ip := range []string{"::1", "fe80::1", "fd00::1", "ff02::1", "100.64.0.1", "10.0.0.1", "240.0.0.1", "192.0.2.1"} {
		if matches(privateNetworks(), ip) != 1 {
			t.Error(ip)
		}
	}
	for _, ip := range []string{"8.8.8.8", "2606:4700:4700::1111"} {
		if matches(privateNetworks(), ip) != 0 {
			t.Error(ip)
		}
	}
}

func TestCloudFrontServiceFilter(t *testing.T) {
	feed := `{"prefixes":[{"service":"CLOUDFRONT","ip_prefix":"192.0.2.0/24"},{"service":"EC2","ip_prefix":"198.51.100.0/24"}],"ipv6_prefixes":[{"service":"CLOUDFRONT_ORIGIN_FACING","ipv6_prefix":"2001:db8::/32"}]}`
	ranges, err := parseCloudFront(strings.NewReader(feed))
	if err != nil || len(ranges) != 2 || matches(ranges, "192.0.2.1") != 1 || matches(ranges, "2001:db8::1") != 1 || matches(ranges, "198.51.100.1") != 0 {
		t.Fatalf("unexpected ranges %v, error %v", ranges, err)
	}
	for _, bad := range []string{"{}", strings.Replace(feed, "192.0.2.0/24", "0.0.0.0/0", 1), strings.Replace(feed, "ipv6_prefixes", "missing", 1)} {
		if _, err := parseCloudFront(strings.NewReader(bad)); err == nil {
			t.Fatal("accepted invalid feed")
		}
	}
}

func TestCISUnion(t *testing.T) {
	groups := map[string][]*geoip.CIDR{}
	for i, cc := range []string{"AM", "AZ", "BY", "KZ", "KG", "MD", "RU", "TJ", "TM", "UZ", "UA", "GE"} {
		a := netip.AddrFrom4([4]byte{192, 0, 2, byte(i)})
		groups["ORGS-"+cc] = []*geoip.CIDR{cidr(netip.PrefixFrom(a, 32))}
	}
	addUnions(groups)
	for i := 0; i < 12; i++ {
		a := netip.AddrFrom4([4]byte{192, 0, 2, byte(i)})
		if (matches(groups["ALL-CIS"], a.String()) > 0) != (i < 10) {
			t.Errorf("wrong CIS membership for %s", a)
		}
	}
}
