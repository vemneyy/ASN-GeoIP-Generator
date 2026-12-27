package main

import (
	"archive/zip"
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"net"
	"net/http"
	"net/netip"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/vemneyy/ASN-GeoIP-Generator/proto/geoip"
)

var httpClient = &http.Client{
	Timeout: 10 * time.Minute,
}

const nroStatsURL = "https://ftp.ripe.net/pub/stats/ripencc/nro-stats/latest/nro-delegated-stats"

// ipRange is an inclusive range of addresses of a single family.
type ipRange struct {
	start, end *big.Int
	bits       int // 32 for IPv4, 128 for IPv6
}

type nroStats struct {
	ripeRanges    []ipRange
	apnicRanges   []ipRange
	afrinicRanges []ipRange
	asnCountry    map[uint32]string
	orgRanges     map[string][]ipRange // keyed by country code
}

func main() {
	if err := os.MkdirAll("output", 0755); err != nil {
		fmt.Printf("Error creating output directory: %v\n", err)
		os.Exit(1)
	}

	fmt.Println("Downloading RIPE RIS routing tables...")
	asnData, err := routeData()
	if err != nil {
		fmt.Printf("Error processing ASN data: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("  ASN groups extracted: %d\n", len(asnData))

	fmt.Println("\nDownloading registry delegation stats from NRO...")
	groups, err := registryGroups(asnData, nroStatsURL, time.Sleep)
	if err != nil {
		fmt.Printf("Registry groups unavailable: %v\n", err)
		os.Exit(1)
	}
	addUnions(groups)
	asnData["PRIVATE"] = privateNetworks()
	for tag, cidrs := range groups {
		asnData[tag] = cidrs
	}

	fmt.Println("\nApplying custom aliases from aliases.json...")
	aliases, err := loadAliases("aliases.json")
	if err != nil {
		fmt.Printf("  Error loading aliases.json: %v\n", err)
		os.Exit(1)
	} else if len(aliases) > 0 {
		if err := applyAliases(asnData, aliases); err != nil {
			fmt.Println(err)
			os.Exit(1)
		}
	} else {
		fmt.Println("  No aliases.json found or file is empty, skipping.")
	}

	for _, cidrs := range asnData {
		sortCIDRs(cidrs)
	}

	fmt.Println("\nGenerating asn.dat...")
	if err := generateDatFile(asnData, "output/asn.dat"); err != nil {
		fmt.Printf("Error generating asn.dat: %v\n", err)
		os.Exit(1)
	}
	fmt.Println("Generated asn.dat (ASN numbers + country groups + aliases)")

	fmt.Println("\nGenerating asn-text.zip...")
	if err := generateTextFilesZip(asnData, "output/asn-text.zip"); err != nil {
		fmt.Printf("Error generating asn-text.zip: %v\n", err)
		os.Exit(1)
	}
	fmt.Println("Generated asn-text.zip (text files with IP networks)")

	fmt.Println("\nDone!")
}

func sortCIDRs(cidrs []*geoip.CIDR) {
	sort.Slice(cidrs, func(i, j int) bool {
		lenI := len(cidrs[i].Ip)
		lenJ := len(cidrs[j].Ip)

		if lenI != lenJ {
			return lenI < lenJ
		}

		cmp := bytes.Compare(cidrs[i].Ip, cidrs[j].Ip)
		if cmp != 0 {
			return cmp < 0
		}

		return cidrs[i].Prefix < cidrs[j].Prefix
	})
}

func loadAliases(filename string) (map[string][]string, error) {
	data, err := os.ReadFile(filename)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}

	var aliases map[string][]string
	if err := json.Unmarshal(data, &aliases); err != nil {
		return nil, fmt.Errorf("invalid json format: %w", err)
	}
	return aliases, nil
}

func applyAliases(asnData map[string][]*geoip.CIDR, aliases map[string][]string) error {
	var cloudfront []*geoip.CIDR
	for aliasName, asns := range aliases {
		var combined []*geoip.CIDR

		for _, asn := range asns {
			asnKey := strings.ToUpper(strings.TrimSpace(asn))
			if asnKey == "AWS:CLOUDFRONT" {
				if cloudfront == nil {
					var err error
					cloudfront, err = retrySource("AWS CloudFront", time.Sleep, downloadCloudFront)
					if err != nil {
						return err
					}
				}
				combined = append(combined, cloudfront...)
				continue
			}
			if !strings.HasPrefix(asnKey, "AS") {
				asnKey = "AS" + asnKey
			}

			if cidrs, ok := asnData[asnKey]; ok {
				combined = append(combined, cidrs...)
			} else {
				fmt.Printf("    WARNING: ASN %s not found for alias '%s'\n", asnKey, aliasName)
			}
		}

		if len(combined) > 0 {
			asnData[aliasName] = union(combined)
			fmt.Printf("  Created alias: '%s' (%d sources, %d CIDR blocks)\n", aliasName, len(asns), len(asnData[aliasName]))
		}
	}
	return nil
}

// Retry the entire registry step so an incomplete response cannot leak into the next attempt.
func registryGroups(asns map[string][]*geoip.CIDR, url string, sleep func(time.Duration)) (map[string][]*geoip.CIDR, error) {
	return retrySource("NRO", sleep, func() (map[string][]*geoip.CIDR, error) { return loadGroups(asns, url) })
}

func retrySource[T any](name string, sleep func(time.Duration), load func() (T, error)) (T, error) {
	const attempts = 5
	var zero T
	var err error
	for attempt := 1; attempt <= attempts; attempt++ {
		var result T
		result, err = load()
		if err == nil {
			return result, nil
		}
		fmt.Printf("%s attempt %d/%d failed: %v\n", name, attempt, attempts, err)
		if attempt < attempts {
			delay := 10 * time.Second << (attempt - 1)
			fmt.Printf("Retrying in %s\n", delay)
			sleep(delay)
		}
	}
	return zero, fmt.Errorf("%s after %d attempts: %w", name, attempts, err)
}

func loadGroups(asns map[string][]*geoip.CIDR, url string) (map[string][]*geoip.CIDR, error) {
	stats, err := downloadNROStats(url)
	if err != nil {
		return nil, err
	}
	groups := buildCountryData(asns, stats.asnCountry)
	countries := len(groups)
	for cc, ranges := range stats.orgRanges {
		groups["ORGS-"+cc] = rangesToCIDRs(ranges)
	}
	if err := addAssignments(groups, stats.ripeRanges, ripeBase); err != nil {
		return nil, err
	}
	if err := addAssignments(groups, stats.apnicRanges, "https://ftp.apnic.net/apnic/whois/apnic.db."); err != nil {
		return nil, err
	}
	if err := addAssignments(groups, stats.afrinicRanges, afrinicDump); err != nil {
		return nil, err
	}
	// Preserve coverage for the three countries supported by earlier releases.
	for _, cc := range []string{"RU", "BY", "KZ"} {
		for _, prefix := range []string{"AS-", "ORGS-"} {
			if len(groups[prefix+cc]) == 0 {
				return nil, fmt.Errorf("missing or empty required tag %s%s", prefix, cc)
			}
		}
	}
	fmt.Printf("Built %d AS groups and %d ORGS groups\n", countries, len(groups)-countries)
	return groups, nil
}

func downloadNROStats(url string) (*nroStats, error) {
	fmt.Printf("  Downloading %s...\n", url)
	resp, err := httpClient.Get(url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("failed to download %s: status %d", url, resp.StatusCode)
	}

	stats := &nroStats{
		asnCountry: make(map[uint32]string),
		orgRanges:  make(map[string][]ipRange),
	}

	expected, actual := map[string]int{}, map[string]int{}
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 1024*1024), 1024*1024)

	for scanner.Scan() {
		line := scanner.Text()
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		// registry|cc|type|start|value|date|status[|opaque-id|...]
		fields := strings.Split(line, "|")
		if len(fields) == 6 && fields[5] == "summary" {
			n, err := strconv.Atoi(fields[4])
			if err != nil || n <= 0 {
				return nil, fmt.Errorf("invalid NRO summary %q", line)
			}
			expected[fields[2]] = n
			continue
		}
		if len(fields) < 7 {
			continue
		}

		actual[fields[2]]++
		status := fields[6]
		if status != "allocated" && status != "assigned" {
			continue
		}

		cc := strings.ToUpper(strings.TrimSpace(fields[1]))
		if !isCountryCode(cc) {
			continue
		}

		switch fields[2] {
		case "asn":
			start, err := strconv.ParseUint(fields[3], 10, 32)
			if err != nil {
				continue
			}

			count, err := strconv.ParseUint(fields[4], 10, 64)
			if err != nil || count == 0 {
				continue
			}

			for i := uint64(0); i < count; i++ {
				asn := start + i
				if asn > math.MaxUint32 {
					break
				}
				stats.asnCountry[uint32(asn)] = cc
			}

		case "ipv4", "ipv6":
			r, ok := parseDelegatedRange(fields[2], fields[3], fields[4])
			if !ok {
				continue
			}
			if fields[0] == "ripencc" {
				stats.ripeRanges = append(stats.ripeRanges, r)
				continue
			}
			if fields[0] == "apnic" {
				stats.apnicRanges = append(stats.apnicRanges, r)
				continue
			}
			if fields[0] == "afrinic" {
				stats.afrinicRanges = append(stats.afrinicRanges, r)
				continue
			}
			stats.orgRanges[cc] = append(stats.orgRanges[cc], r)
		}
	}

	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("error reading NRO stats: %w", err)
	}

	for _, kind := range []string{"asn", "ipv4", "ipv6"} {
		if expected[kind] == 0 || actual[kind] != expected[kind] {
			return nil, fmt.Errorf("incomplete NRO %s: got %d records, expected %d", kind, actual[kind], expected[kind])
		}
	}
	if len(stats.asnCountry) == 0 {
		return nil, fmt.Errorf("parsed 0 ASN-to-country records (unexpected format?)")
	}

	return stats, nil
}

// parseDelegatedRange converts a delegated-stats record into an address range.
// For IPv4 the value is the number of addresses (not always a power of two);
// for IPv6 it is the prefix length.
func parseDelegatedRange(family, startStr, value string) (ipRange, bool) {
	ip := net.ParseIP(startStr)
	if ip == nil {
		return ipRange{}, false
	}

	if family == "ipv4" {
		v4 := ip.To4()
		if v4 == nil {
			return ipRange{}, false
		}
		count, err := strconv.ParseUint(value, 10, 64)
		if err != nil || count == 0 {
			return ipRange{}, false
		}
		start := new(big.Int).SetBytes(v4)
		end := new(big.Int).Add(start, new(big.Int).SetUint64(count-1))
		if end.BitLen() > 32 {
			return ipRange{}, false
		}
		return ipRange{start: start, end: end, bits: 32}, true
	}

	v6 := ip.To16()
	if v6 == nil || ip.To4() != nil {
		return ipRange{}, false
	}
	prefix, err := strconv.Atoi(value)
	if err != nil || prefix < 0 || prefix > 128 {
		return ipRange{}, false
	}
	start := new(big.Int).SetBytes(v6)
	hostBits := uint(128 - prefix)
	// align the start to the prefix boundary
	start.Rsh(start, hostBits).Lsh(start, hostBits)
	size := new(big.Int).Lsh(big.NewInt(1), hostBits)
	end := new(big.Int).Add(start, size)
	end.Sub(end, big.NewInt(1))
	return ipRange{start: start, end: end, bits: 128}, true
}

// rangesToCIDRs merges overlapping/adjacent ranges and splits the result into
// the minimal set of CIDR blocks (IPv4 first, then IPv6).
func rangesToCIDRs(ranges []ipRange) []*geoip.CIDR {
	var result []*geoip.CIDR

	for _, bits := range []int{32, 128} {
		var fam []ipRange
		for _, r := range ranges {
			if r.bits == bits {
				fam = append(fam, r)
			}
		}
		if len(fam) == 0 {
			continue
		}

		sort.Slice(fam, func(i, j int) bool {
			return fam[i].start.Cmp(fam[j].start) < 0
		})

		one := big.NewInt(1)
		merged := []ipRange{{start: new(big.Int).Set(fam[0].start), end: new(big.Int).Set(fam[0].end), bits: bits}}
		for _, r := range fam[1:] {
			last := &merged[len(merged)-1]
			next := new(big.Int).Add(last.end, one)
			if r.start.Cmp(next) <= 0 {
				if r.end.Cmp(last.end) > 0 {
					last.end.Set(r.end)
				}
				continue
			}
			merged = append(merged, ipRange{start: new(big.Int).Set(r.start), end: new(big.Int).Set(r.end), bits: bits})
		}

		for _, r := range merged {
			result = append(result, rangeToCIDRs(r)...)
		}
	}

	return result
}

func rangeToCIDRs(r ipRange) []*geoip.CIDR {
	var out []*geoip.CIDR
	byteLen := r.bits / 8
	one := big.NewInt(1)
	cur := new(big.Int).Set(r.start)

	for cur.Cmp(r.end) <= 0 {
		// largest block aligned at cur
		hostBits := r.bits
		if cur.Sign() != 0 {
			hostBits = int(cur.TrailingZeroBits())
		}
		// shrink until it fits inside the range
		for hostBits > 0 {
			blockEnd := new(big.Int).Lsh(one, uint(hostBits))
			blockEnd.Add(blockEnd, cur).Sub(blockEnd, one)
			if blockEnd.Cmp(r.end) <= 0 {
				break
			}
			hostBits--
		}

		ip := make([]byte, byteLen)
		cur.FillBytes(ip)
		out = append(out, &geoip.CIDR{Ip: ip, Prefix: uint32(r.bits - hostBits)})

		cur.Add(cur, new(big.Int).Lsh(one, uint(hostBits)))
	}

	return out
}

func isCountryCode(s string) bool {
	if len(s) != 2 || s == "ZZ" {
		return false
	}
	for _, r := range s {
		if r < 'A' || r > 'Z' {
			return false
		}
	}
	return true
}

func buildCountryData(asnData map[string][]*geoip.CIDR, asnCountry map[uint32]string) map[string][]*geoip.CIDR {
	countryData := make(map[string][]*geoip.CIDR)

	keys := make([]string, 0, len(asnData))
	for k := range asnData {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	for _, asnKey := range keys {
		numStr := strings.TrimPrefix(asnKey, "AS")
		num, err := strconv.ParseUint(numStr, 10, 32)
		if err != nil {
			continue
		}

		cc, ok := asnCountry[uint32(num)]
		if !ok {
			continue
		}

		countryKey := "AS-" + cc
		countryData[countryKey] = append(countryData[countryKey], asnData[asnKey]...)
	}

	return countryData
}

func generateDatFile(data map[string][]*geoip.CIDR, outputPath string) error {
	list := &geoip.GeoIPList{}

	keys := make([]string, 0, len(data))
	for k := range data {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	for _, name := range keys {
		cidrs := data[name]
		entry := &geoip.GeoIP{
			CountryCode: name,
			Cidr:        cidrs,
		}
		list.Entry = append(list.Entry, entry)
	}

	out, err := proto.Marshal(list)
	if err != nil {
		return err
	}

	return os.WriteFile(outputPath, out, 0644)
}

func generateTextFilesZip(data map[string][]*geoip.CIDR, outputPath string) error {
	zipFile, err := os.Create(outputPath)
	if err != nil {
		return err
	}
	defer zipFile.Close()

	zipWriter := zip.NewWriter(zipFile)

	keys := make([]string, 0, len(data))
	for k := range data {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	for _, name := range keys {
		cidrs := data[name]

		filename := strings.ToLower(name) + ".txt"

		writer, err := zipWriter.Create(filename)
		if err != nil {
			return err
		}

		for _, cidr := range cidrs {
			ip, ok := netip.AddrFromSlice(cidr.Ip)
			if !ok {
				return fmt.Errorf("invalid IP in %s", name)
			}
			line := fmt.Sprintf("%s/%d\n", ip.String(), cidr.Prefix)
			if _, err := writer.Write([]byte(line)); err != nil {
				return err
			}
		}
	}

	return zipWriter.Close()
}
