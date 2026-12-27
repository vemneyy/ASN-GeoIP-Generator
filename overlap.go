package main

import (
	"container/heap"
	"encoding/binary"
	"net/netip"
	"sort"

	"github.com/vemneyy/ASN-GeoIP-Generator/proto/geoip"
	"go4.org/netipx"
)

type rangeBoundary struct {
	at, width uint64
	country   string
	start     bool
}

type rangeWidths []uint64

func (w rangeWidths) Len() int           { return len(w) }
func (w rangeWidths) Less(i, j int) bool { return w[i] < w[j] }
func (w rangeWidths) Swap(i, j int)      { w[i], w[j] = w[j], w[i] }
func (w *rangeWidths) Push(x any)        { *w = append(*w, x.(uint64)) }
func (w *rangeWidths) Pop() any {
	last := len(*w) - 1
	x := (*w)[last]
	*w = (*w)[:last]
	return x
}

// APNIC includes IPv4 assignments that overlap without being nested.
// Split at both boundaries and prefer the shortest active assignment.
func resolveIPv4Overlaps(rows []assignment, scope *netipx.IPSet) (map[string][]*geoip.CIDR, error) {
	toInt := func(a netip.Addr) uint64 {
		b := a.As4()
		return uint64(binary.BigEndian.Uint32(b[:]))
	}
	toAddr := func(i uint64) netip.Addr {
		var b [4]byte
		binary.BigEndian.PutUint32(b[:], uint32(i))
		return netip.AddrFrom4(b)
	}
	bounds := make([]rangeBoundary, 0, len(rows)*2)
	for _, r := range rows {
		lo, end := toInt(r.lo), toInt(r.hi)+1
		bounds = append(bounds, rangeBoundary{lo, end - lo, r.cc, true}, rangeBoundary{end, end - lo, r.cc, false})
	}
	sort.Slice(bounds, func(i, j int) bool { return bounds[i].at < bounds[j].at })
	var widths rangeWidths
	active := make(map[uint64]map[string]int)
	sets := make(map[string]*netipx.IPSetBuilder)
	for i := 0; i < len(bounds); {
		point := bounds[i].at
		for i < len(bounds) && bounds[i].at == point {
			b := bounds[i]
			counts := active[b.width]
			if b.start {
				if counts == nil {
					counts = make(map[string]int)
					active[b.width] = counts
					heap.Push(&widths, b.width)
				}
				counts[b.country]++
			} else {
				counts[b.country]--
				if counts[b.country] == 0 {
					delete(counts, b.country)
				}
			}
			i++
		}
		for len(widths) > 0 && len(active[widths[0]]) == 0 {
			delete(active, heap.Pop(&widths).(uint64))
		}
		if i == len(bounds) || len(widths) == 0 {
			continue
		}
		countries := active[widths[0]]
		if len(countries) != 1 {
			continue
		}
		for cc := range countries {
			if !isCountryCode(cc) {
				continue
			}
			if sets[cc] == nil {
				sets[cc] = new(netipx.IPSetBuilder)
			}
			sets[cc].AddRange(netipx.IPRangeFrom(toAddr(point), toAddr(bounds[i].at-1)))
		}
	}
	return scopedAssignments(sets, scope)
}
