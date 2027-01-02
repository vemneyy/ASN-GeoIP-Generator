package main

import (
	"bufio"
	"compress/gzip"
	"fmt"
	"io"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/vemneyy/ASN-GeoIP-Generator/proto/geoip"
	"go4.org/netipx"
)

type route struct {
	prefix netip.Prefix
	origin uint32
}

func readRoutes(r io.Reader, version int) ([]route, error) {
	var routes []route
	s := bufio.NewScanner(r)
	for s.Scan() {
		f := strings.Fields(s.Text())
		if len(f) == 0 || strings.HasPrefix(f[0], "%") {
			continue
		}
		if len(f) != 3 {
			return nil, fmt.Errorf("invalid RIS row %q", s.Text())
		}
		p, err := netip.ParsePrefix(f[1])
		if err != nil || p.Addr().Is4() != (version == 4) {
			return nil, fmt.Errorf("invalid IPv%d prefix %q", version, f[1])
		}
		if p.Bits() == 0 {
			continue
		}
		for _, v := range strings.Split(strings.Trim(f[0], "{}"), ",") {
			n, err := strconv.ParseUint(v, 10, 32)
			if err != nil {
				return nil, fmt.Errorf("invalid origin: %w", err)
			}
			if n != 0 && n != 4294967295 {
				routes = append(routes, route{p.Masked(), uint32(n)})
			}
		}
	}
	if err := s.Err(); err != nil {
		return nil, err
	}
	if len(routes) == 0 {
		return nil, fmt.Errorf("empty IPv%d dump", version)
	}
	return routes, nil
}

func downloadRoutes(version int) ([]route, error) {
	url := fmt.Sprintf("https://www.ris.ripe.net/dumps/riswhoisdump.IPv%d.gz", version)
	return sourceSnapshot(url, time.Sleep, func(r io.Reader) ([]route, error) {
		gz, err := gzip.NewReader(r)
		if err != nil {
			return nil, err
		}
		defer gz.Close()
		return readRoutes(gz, version)
	})
}

func routeData() (map[string][]*geoip.CIDR, error) {
	data := make(map[string][]*geoip.CIDR)
	for _, v := range []int{4, 6} {
		rows, err := downloadRoutes(v)
		if err != nil {
			return nil, err
		}
		fmt.Printf("IPv%d: %d route origins\n", v, len(rows))
		resolve(rows, data)
	}
	return data, nil
}

func cidr(p netip.Prefix) *geoip.CIDR {
	return &geoip.CIDR{Ip: p.Addr().AsSlice(), Prefix: uint32(p.Bits())}
}

// Sort parents before descendants. Each recursive call consumes one subtree,
// subtracting direct children once from every origin of the parent.
func resolve(rows []route, data map[string][]*geoip.CIDR) {
	slices.SortFunc(rows, func(a, b route) int {
		if c := a.prefix.Addr().Compare(b.prefix.Addr()); c != 0 {
			return c
		}
		if c := a.prefix.Bits() - b.prefix.Bits(); c != 0 {
			return c
		}
		return int(int64(a.origin) - int64(b.origin))
	})
	rows = slices.Compact(rows)
	var visit func(int) int
	visit = func(i int) int {
		p := rows[i].prefix
		end := i + 1
		for end < len(rows) && rows[end].prefix == p {
			end++
		}
		j := end
		pieces := []netip.Prefix{p}
		if j < len(rows) && p.Contains(rows[j].prefix.Addr()) {
			var b netipx.IPSetBuilder
			b.AddPrefix(p)
			for j < len(rows) && p.Contains(rows[j].prefix.Addr()) {
				b.RemovePrefix(rows[j].prefix)
				j = visit(j)
			}
			pieces = prefixes(&b)
		}
		for _, part := range pieces {
			c := cidr(part)
			for _, r := range rows[i:end] {
				tag := "AS" + strconv.FormatUint(uint64(r.origin), 10)
				data[tag] = append(data[tag], c)
			}
		}
		return j
	}
	for i := 0; i < len(rows); {
		i = visit(i)
	}
}

func prefixes(b *netipx.IPSetBuilder) []netip.Prefix {
	set, err := b.IPSet()
	if err != nil {
		panic(err)
	} // Only validated netip prefixes enter the builder.
	return set.Prefixes()
}

func union(lists ...[]*geoip.CIDR) []*geoip.CIDR {
	var b netipx.IPSetBuilder
	for _, list := range lists {
		for _, c := range list {
			a, ok := netip.AddrFromSlice(c.Ip)
			if !ok {
				panic("invalid CIDR address")
			}
			b.AddPrefix(netip.PrefixFrom(a, int(c.Prefix)))
		}
	}
	var out []*geoip.CIDR
	for _, p := range prefixes(&b) {
		out = append(out, cidr(p))
	}
	return out
}

func addUnions(groups map[string][]*geoip.CIDR) {
	codes := map[string]bool{}
	for tag, list := range groups {
		kind, cc, ok := strings.Cut(tag, "-")
		if ok && isCountryCode(cc) && (kind == "AS" || kind == "ORGS") {
			codes[cc] = true
			if kind == "AS" {
				groups[tag] = union(list)
			}
		}
	}
	for cc := range codes {
		groups["ALL-"+cc] = union(groups["AS-"+cc], groups["ORGS-"+cc])
	}
	// CIS includes participating states and associate member Turkmenistan.
	var cis [][]*geoip.CIDR
	for _, cc := range []string{"AM", "AZ", "BY", "KZ", "KG", "MD", "RU", "TJ", "TM", "UZ"} {
		cis = append(cis, groups["ALL-"+cc])
	}
	if combined := union(cis...); len(combined) > 0 {
		groups["ALL-CIS"] = combined
	}

}

// Broad special-use policy, including multicast and reserved IPv6 space
// outside 2000::/3. Keep separate from observed routes and registrations.
func privateNetworks() []*geoip.CIDR {
	const networks = `
0.0.0.0/8 10.0.0.0/8 100.64.0.0/10 127.0.0.0/8 169.254.0.0/16
172.16.0.0/12 192.0.0.0/24 192.0.2.0/24 192.31.196.0/24 192.52.193.0/24
192.88.99.0/24 192.168.0.0/16 192.175.48.0/24 198.18.0.0/15
198.51.100.0/24 203.0.113.0/24 224.0.0.0/4 240.0.0.0/4
::/3 4000::/2 8000::/2 c000::/3 e000::/4 f000::/5 f800::/6 fc00::/7 fe00::/9 fe80::/10 fec0::/10 ff00::/8 2001::/23 2001:db8::/32 2002::/16
2620:4f:8000::/48 3fff::/20`
	var out []*geoip.CIDR
	for _, s := range strings.Fields(networks) {
		out = append(out, cidr(netip.MustParsePrefix(s)))
	}
	return out
}
