package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/netip"

	"github.com/vemneyy/ASN-GeoIP-Generator/proto/geoip"
)

func downloadCloudFront() ([]*geoip.CIDR, error) {
	resp, err := httpClient.Get("https://ip-ranges.amazonaws.com/ip-ranges.json")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("AWS ranges: %s", resp.Status)
	}
	return parseCloudFront(resp.Body)
}

func parseCloudFront(r io.Reader) ([]*geoip.CIDR, error) {
	type entry struct {
		Service string
		IPv4    string `json:"ip_prefix"`
		IPv6    string `json:"ipv6_prefix"`
	}
	var feed struct {
		V4 []entry `json:"prefixes"`
		V6 []entry `json:"ipv6_prefixes"`
	}
	if err := json.NewDecoder(r).Decode(&feed); err != nil {
		return nil, err
	}
	var result []*geoip.CIDR
	for i, rows := range [][]entry{feed.V4, feed.V6} {
		start := len(result)
		for _, row := range rows {
			if row.Service != "CLOUDFRONT" && row.Service != "CLOUDFRONT_ORIGIN_FACING" {
				continue
			}
			raw := row.IPv4
			if i == 1 {
				raw = row.IPv6
			}
			p, err := netip.ParsePrefix(raw)
			if err != nil || p.Bits() == 0 || p.Addr().Is4() != (i == 0) {
				return nil, fmt.Errorf("invalid CloudFront prefix %q", raw)
			}
			result = append(result, cidr(p.Masked()))
		}
		if len(result) == start {
			return nil, fmt.Errorf("missing CloudFront IPv4 or IPv6 ranges")
		}
	}
	return result, nil
}
