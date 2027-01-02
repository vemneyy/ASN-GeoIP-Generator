# ASN GeoIP Generator

The generator builds IPv4 and IPv6 routing groups for Xray and V2Ray from RIPE RIS, the RIPE Database and NRO.

## Data Source

- [RIPE RISwhois](https://www.ris.ripe.net/dumps/) provides the IPv4 and IPv6 origin tables.
- [NRO delegated statistics](https://ftp.ripe.net/pub/stats/ripencc/nro-stats/latest/nro-delegated-stats) - the combined RIR (ARIN/RIPE/APNIC/LACNIC/AFRINIC) registry that maps every allocated/assigned ASN **and IPv4/IPv6 block** to the country it is registered/delegated to.

## Output Formats

- `asn.dat` - A V2Ray/Xray-compatible database file containing both per-ASN data and per-country ASN groups.
- `asn-text.zip` - A ZIP archive containing plain text files with IP subnets listed on each line:
    - per-ASN files: `as1.txt`, `as13335.txt`, …
    - per-country files: `as-ru.txt`, `as-us.txt`, …
    - registration files, for example: `orgs-ru.txt`, `orgs-by.txt`, `orgs-kz.txt`

## Provider aliases

- `AS-CLOUDFLARE` combines Cloudflare networks, including Spectrum.
- `AS-GOOGLE` includes Google Cloud, YouTube and Google Fiber.
- `AS-AWS` combines selected AWS origins and the entire CloudFront group.
- `AS-CLOUDFRONT` includes only the IPv4 and IPv6 ranges AWS labels `CLOUDFRONT` or `CLOUDFRONT_ORIGIN_FACING`.

The ASN lists in [aliases.json](aliases.json) are curated from [RIPE AS names](https://ftp.ripe.net/ripe/asnames/asn.txt). Provider networks can host third-party services. For CloudFront, the special entry `AWS:CLOUDFRONT` fetches the [AWS IP ranges](https://ip-ranges.amazonaws.com/ip-ranges.json) once per build with up to five attempts. Missing either address family or exhausting retries stops publication.

## Using AS Numbers

Route traffic to IP addresses belonging to specific autonomous systems by their AS numbers:

```
asn.dat:AS13238
asn.dat:AS15169
asn.dat:AS13335
```

## Using Country ASN Groups

Each country group (`AS-XX`, where `XX` is the ISO 3166-1 alpha-2 code) contains the IP networks of **every** ASN registered/delegated to that country, combined into a single tag:

```
asn.dat:AS-RU
asn.dat:AS-US
asn.dat:AS-DE
```

> Note: a handful of non-country region codes used by the registries may also appear — `AS-EU` (RIPE multi-country) and `AS-AP` (APNIC region). Codes marked unknown (`ZZ`) are skipped.

## Using Registration Groups (ORGS-XX)

The generator uses NRO to identify allocated and assigned address space. Within RIPE NCC, APNIC and AFRINIC space, the narrowest matching [RIPE Database inetnum or inet6num object](https://ftp.ripe.net/ripe/dbase/split/) determines the country. A more specific assignment replaces the parent country only inside its own range. Missing, unknown or conflicting country codes on that object leave the range unclassified. For ARIN and LACNIC the generator uses NRO delegation codes.

```
asn.dat:ORGS-RU
asn.dat:ORGS-BY
asn.dat:ORGS-KZ
```

The registration code does not establish physical location or legal ownership. For example, if a /24 has code NL within a RU /22, it belongs to `ORGS-NL` and is excluded from `ORGS-RU`. It can still appear in `ALL-RU` through `AS-RU`.

The generator creates an ORGS group for every two-letter country or region code with eligible IP blocks, except unknown code `ZZ`. Regional groups such as `ORGS-EU` and `ORGS-AP` contain only blocks recorded under that exact code. They do not combine national groups.

The build requires both RIS dumps and NRO statistics. Public RIPE NCC, APNIC and AFRINIC WHOIS dumps refine the registration data. Each source gets up to five attempts with delays of 10, 20, 40 and 80 seconds. HTTP errors, read failures, corrupt gzip streams, empty route tables and NRO record counts that disagree with the ASN, IPv4 or IPv6 summaries fail the attempt. Both AS and ORGS groups must also be nonempty for RU, BY and KZ. After retries, the generator can use the last validated copy of the specific failed source for up to 14 days. Source snapshots are stored in `.source-snapshots` by default, configurable via `ASN_SNAPSHOT_DIR`. The workflow restores and saves them through GitHub Actions Cache, including valid downloads from runs that fail later. The build summary identifies fresh and fallback sources. If a WHOIS source has no usable snapshot after retries, the build skips that refinement and uses NRO delegation country codes for the affected registry and address families. The job summary records the downgrade. If a required source such as RIS or NRO is unavailable without a usable snapshot, publication stops and the previous release stays available.

## Routing and combined groups

For each address, the longest observed prefix wins. A more specific route overrides its parent only within that subnet. All origins of an equally specific route share the prefix. The generator includes each numeric member of a reported AS set as a possible origin. Default routes are ignored. RIS observations can include transient announcements.

- `ALL-XX` combines `AS-XX` and `ORGS-XX` for every country and region, merging overlapping and adjacent ranges. When only one group exists, it supplies the entire result. For example, `ALL-EU` uses the registry code EU. It does not aggregate member states.
- `ALL-CIS` combines `ALL-AM`, `ALL-AZ`, `ALL-BY`, `ALL-KZ`, `ALL-KG`, `ALL-MD`, `ALL-RU`, `ALL-TJ`, `ALL-TM`, and `ALL-UZ`. The routing group includes Moldova and associate participant Turkmenistan.
- `PRIVATE` is a broad static list in `privateNetworks` covering private, shared, loopback, link-local, documentation, benchmark, multicast, reserved and special-purpose space. It includes IPv6 outside 2000::/3 and some globally reachable special services. Review the list before using it to bypass a proxy. The tag is independent of AS and ORGS membership.

The ZIP includes a lowercase text file for every tag, including `private.txt` and `all-ru.txt`.

**V2Ray/Xray Configuration Example:**

```json
{
  "routing": {
    "rules": [
      {
        "type": "field",
        "outboundTag": "direct",
        "ip": [
          "ext:asn.dat:AS13238",
          "ext:asn.dat:AS44534",
          "ext:asn.dat:AS-RU",
          "ext:asn.dat:ORGS-RU"
        ]
      }
    ]
  }
}
```

### Popular AS Numbers

| AS Number | Organization |
|-----------|--------------|
| AS13238 | Yandex LLC |
| AS44534 | Yandex.Cloud LLC |
| AS200350 | Yandex.Cloud LLC |
| AS15169 | Google LLC |
| AS13335 | Cloudflare, Inc. |
| AS32934 | Meta Platforms, Inc. (Facebook) |
| AS16509 | Amazon.com, Inc. (AWS) |
| AS62041 | Telegram Messenger Inc |
| AS59930 | Telegram Messenger LLP |

### Country Group Examples

| Tag | Meaning |
|-----|---------|
| AS-RU | All ASNs registered to Russia |
| AS-US | All ASNs registered to the United States |
| AS-DE | All ASNs registered to Germany |
| AS-CN | All ASNs registered to China |
| ORGS-RU | All IP blocks registered to organisations in Russia |
| ORGS-BY | All IP blocks registered to organisations in Belarus |
| ORGS-KZ | All IP blocks registered to organisations in Kazakhstan |

## Download

The latest version of the files is always available at the following links:

- **asn.dat**
    - [https://raw.githubusercontent.com/vemneyy/ASN-GeoIP-Generator/release/asn.dat](https://raw.githubusercontent.com/vemneyy/ASN-GeoIP-Generator/release/asn.dat)
    - [https://cdn.jsdelivr.net/gh/vemneyy/ASN-GeoIP-Generator@release/asn.dat](https://cdn.jsdelivr.net/gh/vemneyy/ASN-GeoIP-Generator@release/asn.dat)

- **asn-text.zip**
    - [https://raw.githubusercontent.com/vemneyy/ASN-GeoIP-Generator/release/asn-text.zip](https://raw.githubusercontent.com/vemneyy/ASN-GeoIP-Generator/release/asn-text.zip)
    - [https://cdn.jsdelivr.net/gh/vemneyy/ASN-GeoIP-Generator@release/asn-text.zip](https://cdn.jsdelivr.net/gh/vemneyy/ASN-GeoIP-Generator@release/asn-text.zip)

## Build

To compile and run the generator locally:

```bash
go build -o asn-generator ./
./asn-generator
```

## Credits

- [RIPE RIS](https://ris.ripe.net/)
- [Loyalsoldier/geoip](https://github.com/Loyalsoldier/geoip) - Database format reference

- [NRO / RIR delegated statistics](https://www.nro.net/about/rirs/statistics/) - ASN / IP block → country mapping
