package main

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/netip"
	"sort"
	"strings"
	"time"

	"github.com/vemneyy/ASN-GeoIP-Generator/proto/geoip"
	"go4.org/netipx"
)

const ripeBase = "https://ftp.ripe.net/ripe/dbase/split/ripe.db."

const afrinicDump = "https://ftp.afrinic.net/pub/dbase/afrinic.db.gz"

type assignment struct {
	lo, hi netip.Addr
	cc     string
}

func parseAssignments(r io.Reader, kind string) ([]assignment, error) {
	scan := bufio.NewScanner(r)
	scan.Buffer(nil, 1024*1024)
	key := []byte(kind + ":")
	var rows []assignment
	var current assignment
	flush := func() {
		if current.lo.IsValid() {
			rows = append(rows, current)
		}
		current = assignment{}
	}
	for scan.Scan() {
		line := scan.Bytes()
		switch {
		case len(line) == 0:
			flush()
		case bytes.HasPrefix(line, key):
			flush()
			value := strings.TrimSpace(string(line[len(key):]))
			if kind == "inetnum" {
				a, b, _ := strings.Cut(value, "-")
				lo, e1 := netip.ParseAddr(strings.TrimSpace(a))
				hi, e2 := netip.ParseAddr(strings.TrimSpace(b))
				if e1 != nil || e2 != nil || !lo.Is4() || !hi.Is4() || hi.Less(lo) {
					return nil, fmt.Errorf("invalid inetnum %q", value)
				}
				current.lo, current.hi = lo, hi
			} else {
				p, err := netip.ParsePrefix(value)
				if err != nil || !p.Addr().Is6() {
					return nil, fmt.Errorf("invalid inet6num %q", value)
				}
				block := netipx.RangeOfPrefix(p)
				current.lo, current.hi = block.From(), block.To()
			}
		case bytes.HasPrefix(line, []byte("country:")):
			fields := bytes.Fields(line[len("country:"):])
			if len(fields) == 0 {
				continue
			}
			cc := strings.ToUpper(string(fields[0]))
			if current.cc != "" && current.cc != cc {
				cc = "ZZ"
			}
			current.cc = cc
		}
	}
	if err := scan.Err(); err != nil {
		return nil, err
	}
	flush()
	if len(rows) == 0 {
		return nil, fmt.Errorf("empty %s dump", kind)
	}
	return rows, nil
}

// Process parents before their children. Emit only the gaps between children
// for the parent, including when an IPv4 range is not CIDR-aligned.
func resolveAssignments(rows []assignment, scope *netipx.IPSet) (map[string][]*geoip.CIDR, error) {
	sort.Slice(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if a.lo == b.lo {
			return b.hi.Less(a.hi)
		}
		return a.lo.Less(b.lo)
	})
	sets := map[string]*netipx.IPSetBuilder{}
	emit := func(cc string, lo, hi netip.Addr) {
		if !isCountryCode(cc) || !lo.IsValid() || !hi.IsValid() || hi.Less(lo) {
			return
		}
		if sets[cc] == nil {
			sets[cc] = new(netipx.IPSetBuilder)
		}
		sets[cc].AddRange(netipx.IPRangeFrom(lo, hi))
	}
	var stack []assignment
	for _, r := range rows {
		for len(stack) > 0 && stack[len(stack)-1].hi.Less(r.lo) {
			top := stack[len(stack)-1]
			emit(top.cc, top.lo, top.hi)
			stack = stack[:len(stack)-1]
		}
		if len(stack) > 0 {
			parent := &stack[len(stack)-1]
			if parent.hi.Less(r.hi) {
				if r.lo.Is4() {
					return resolveIPv4Overlaps(rows, scope)
				}
				return nil, fmt.Errorf("crossing IPv6 assignments at %s", r.lo)
			}
			emit(parent.cc, parent.lo, r.lo.Prev())
			parent.lo = r.hi.Next()
		}
		stack = append(stack, r)
	}
	for _, r := range stack {
		emit(r.cc, r.lo, r.hi)
	}
	return scopedAssignments(sets, scope)
}

func scopedAssignments(sets map[string]*netipx.IPSetBuilder, scope *netipx.IPSet) (map[string][]*geoip.CIDR, error) {
	result := map[string][]*geoip.CIDR{}
	for cc, b := range sets {
		b.Intersect(scope)
		set, err := b.IPSet()
		if err != nil {
			return nil, err
		}
		for _, p := range set.Prefixes() {
			result[cc] = append(result[cc], cidr(p))
		}
	}
	if len(result) == 0 {
		return nil, fmt.Errorf("no matching registry assignments")
	}
	return result, nil
}

func rangeAddr(n *big.Int, bits int) netip.Addr {
	a, _ := netip.AddrFromSlice(n.FillBytes(make([]byte, bits/8)))
	return a
}

func addAssignments(groups map[string][]*geoip.CIDR, rangesByCountry map[string][]ipRange, base string, sleep func(time.Duration)) error {
	kindsByURL := map[string][]string{}
	scopes := map[string]*netipx.IPSet{}
	var urls []string
	for _, kind := range []string{"inetnum", "inet6num"} {
		var scope netipx.IPSetBuilder
		for _, ranges := range rangesByCountry {
			for _, r := range ranges {
				if (r.bits == 32) == (kind == "inetnum") {
					scope.AddRange(netipx.IPRangeFrom(rangeAddr(r.start, r.bits), rangeAddr(r.end, r.bits)))
				}
			}
		}
		allowed, err := scope.IPSet()
		if err != nil {
			return err
		}
		if len(allowed.Ranges()) == 0 {
			continue
		}
		url := base + kind + ".gz"
		if base == afrinicDump {
			url = base
		}
		if len(kindsByURL[url]) == 0 {
			urls = append(urls, url)
		}
		kindsByURL[url] = append(kindsByURL[url], kind)
		scopes[kind] = allowed
	}
	for _, url := range urls {
		countries, err := sourceSnapshot(url, sleep, func(r io.Reader) (map[string][]*geoip.CIDR, error) {
			combined := map[string][]*geoip.CIDR{}
			for i, kind := range kindsByURL[url] {
				if i > 0 {
					if _, err := r.(io.Seeker).Seek(0, io.SeekStart); err != nil {
						return nil, err
					}
				}
				byCountry, err := resolveAssignmentDump(r, kind, scopes[kind])
				if err != nil {
					return nil, fmt.Errorf("%s: %w", kind, err)
				}
				for cc, list := range byCountry {
					combined[cc] = append(combined[cc], list...)
				}
			}
			return combined, nil
		})
		if errors.Is(err, errUnusableSnapshot) {
			kinds := kindsByURL[url]
			reportSourceLine(fmt.Sprintf("WARNING: skipped WHOIS %s (%s). Using NRO delegation countries", url, strings.Join(kinds, ", ")))
			fmt.Println(err)
			countries = delegationGroups(rangesByCountry, kinds)
		} else if err != nil {
			return err
		}
		for cc, list := range countries {
			tag := "ORGS-" + cc
			groups[tag] = union(groups[tag], list)
		}
	}
	return nil
}

func delegationGroups(rangesByCountry map[string][]ipRange, kinds []string) map[string][]*geoip.CIDR {
	groups := make(map[string][]*geoip.CIDR)
	for cc, ranges := range rangesByCountry {
		var selected []ipRange
		for _, r := range ranges {
			for _, kind := range kinds {
				if (r.bits == 32) == (kind == "inetnum") {
					selected = append(selected, r)
					break
				}
			}
		}
		if len(selected) != 0 {
			groups[cc] = rangesToCIDRs(selected)
		}
	}
	return groups
}

func resolveAssignmentDump(r io.Reader, kind string, scope *netipx.IPSet) (map[string][]*geoip.CIDR, error) {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return nil, err
	}
	defer gz.Close()
	rows, err := parseAssignments(gz, kind)
	if err != nil {
		return nil, err
	}
	return resolveAssignments(rows, scope)
}
