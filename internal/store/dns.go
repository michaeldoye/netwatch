package store

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/michaeldoye/netwatch/internal/netid"
)

const (
	// MaxTopDomains is the longest list of domains a DNS summary returns, as
	// in the prototype.
	MaxTopDomains = 100

	maxDomainLen = 253 // the longest DNS name

	// maxStoredDomains caps the stored spellings of domains one call reads
	// for each list before merging them by name.
	maxStoredDomains = 1000
)

// ClampTop converts the number of domains a tool was asked for to one between
// 1 and MaxTopDomains. It never fails: like the prototype it clamps.
func ClampTop(n int) int {
	return min(max(n, 1), MaxTopDomains)
}

// DomainCount is how many queries named one domain.
//
// Domain is stored text that a device on the network chose: cleaned and
// capped like the strings of a Device, then put in lower case without a
// trailing dot, data to show and never text to interpret. It is not checked
// against the grammar of a DNS name, and it is empty for a stored domain that
// had nothing left after cleaning.
type DomainCount struct {
	Domain string
	Count  int64
}

// DNSSummary summarises the DNS queries recorded over a window.
//
// Queries and Blocked count every query in the window. TopDomains lists the
// most queried domains and TopBlocked the most blocked, each highest count
// first and by name within equal counts. Stored domains that read the same
// after cleaning, whatever their case and with or without a trailing dot, are
// counted as one, so no two entries of a list share a name and a device
// cannot keep a name out of a list by varying its spelling.
//
// Truncated reports that the window held more stored spellings than one call
// reads for a list. The lists then cover only the most frequent spellings: a
// count can fall short, and a name can be missing, wherever a spelling ranked
// below those read. The totals are exact regardless.
type DNSSummary struct {
	Queries    int64
	Blocked    int64
	TopDomains []DomainCount
	TopBlocked []DomainCount
	Truncated  bool
}

// The kinds of row the summary queries return, in their first column.
const (
	dnsTotals        = 0
	dnsDomain        = 1
	dnsBlockedDomain = 2
)

// The summary queries are compile-time constants: the prototype built its
// three from strings, these differ only in a fixed filter.
//
// Each is one statement, so the totals and both lists come from one snapshot,
// and it reads the window once: per_domain is computed a single time and the
// three parts read that. dns_queries is the largest table, so the cost of a
// call is the number of queries in the window, not three times it.
//
// A query is blocked when blocked is a number other than zero, and counts
// once. The prototype summed the column for the total and matched 1 for the
// list; here the two always agree and Blocked never exceeds Queries. Stored
// text and blobs are not blocked. The upper bound on ts ends the index range
// before stored text, as in the event queries. Ordering by the stored domain
// within equal counts makes the rows the limits keep the same on every call.
const (
	dnsPerDomain = `WITH per_domain (domain, n, blocked) AS MATERIALIZED (
	SELECT domain, COUNT(*), SUM(typeof(blocked) IN ('integer', 'real') AND blocked != 0)
	FROM dns_queries
	WHERE ts >= ? AND ts <= 9223372036854775807`
	dnsLists = `
	GROUP BY domain
)
SELECT 0, NULL, COALESCE(SUM(n), 0), COALESCE(SUM(blocked), 0) FROM per_domain
UNION ALL
SELECT * FROM (
	SELECT 1, substr(CAST(domain AS TEXT), 1, 1024), n, 0
	FROM per_domain ORDER BY n DESC, domain LIMIT ?)
UNION ALL
SELECT * FROM (
	SELECT 2, substr(CAST(domain AS TEXT), 1, 1024), blocked, 0
	FROM per_domain WHERE blocked > 0 ORDER BY blocked DESC, domain LIMIT ?)`

	summariseDNS       = dnsPerDomain + dnsLists
	summariseDeviceDNS = dnsPerDomain + ` AND mac = ?` + dnsLists
)

// DNSSummary returns the totals and the top most queried and most blocked
// domains over the queries of every client recorded within window of the
// store's clock. top is clamped by ClampTop and the window to between zero
// and MaxWindow; a query stamped exactly at the window's start is included,
// as are queries stamped ahead of the clock. Both lists are never nil when
// err is nil.
//
// Each list is built from at most maxStoredDomains stored spellings, the most
// frequent. When the window holds more, the summary says so in Truncated. The
// totals always cover every query.
//
// The query reads and groups every DNS query in the window, so its cost grows
// with the window and the traffic (not with the table), and it holds a
// connection and a read snapshot while it runs. The store sets no deadline of
// its own: the caller must pass a context that has one.
func (s *Store) DNSSummary(ctx context.Context, window time.Duration, top int) (DNSSummary, error) {
	return s.dnsSummary(ctx, top, summariseDNS, s.cutoff(window), maxStoredDomains+1, maxStoredDomains+1)
}

// DeviceDNSSummary is DNSSummary over the queries of one device. An invalid
// MAC is netid.ErrInvalidMAC and is never looked up: the zero MAC does not
// mean every device. A MAC that made no queries has an empty summary.
//
// It costs as much as DNSSummary over the same window: the queries of the
// other devices are read and passed over.
func (s *Store) DeviceDNSSummary(ctx context.Context, window time.Duration, mac netid.MAC, top int) (DNSSummary, error) {
	if !mac.IsValid() {
		return DNSSummary{}, fmt.Errorf("dns summary: %w", netid.ErrInvalidMAC)
	}
	return s.dnsSummary(ctx, top, summariseDeviceDNS, s.cutoff(window), mac.String(), maxStoredDomains+1, maxStoredDomains+1)
}

func (s *Store) dnsSummary(ctx context.Context, top int, query string, args ...any) (DNSSummary, error) {
	rows, err := collect(ctx, s.db, scanDNSRow, query, args...)
	if err != nil {
		return DNSSummary{}, fmt.Errorf("dns summary: %w", classify(err))
	}
	var (
		sum                      DNSSummary
		domains, blocked         = make(map[string]int64), make(map[string]int64)
		domainsRead, blockedRead int
	)
	for _, row := range rows {
		switch row.kind {
		case dnsTotals:
			sum.Queries, sum.Blocked = row.n, row.blocked
		case dnsDomain:
			// One row past the cap is read only to learn whether the cap cut
			// anything. It is the least frequent, and is not counted.
			if domainsRead++; domainsRead <= maxStoredDomains {
				domains[row.domain] += row.n
			}
		case dnsBlockedDomain:
			if blockedRead++; blockedRead <= maxStoredDomains {
				blocked[row.domain] += row.n
			}
		}
	}
	sum.Truncated = domainsRead > maxStoredDomains || blockedRead > maxStoredDomains
	top = ClampTop(top)
	sum.TopDomains, sum.TopBlocked = topCounts(domains, top), topCounts(blocked, top)
	return sum, nil
}

// topCounts returns the top entries with the highest counts, highest first
// and by name within equal counts. The result is never nil.
func topCounts(counts map[string]int64, top int) []DomainCount {
	out := make([]DomainCount, 0, len(counts))
	for domain, n := range counts {
		out = append(out, DomainCount{Domain: domain, Count: n})
	}
	slices.SortFunc(out, func(a, b DomainCount) int {
		return cmp.Or(cmp.Compare(b.Count, a.Count), cmp.Compare(a.Domain, b.Domain))
	})
	return out[:min(len(out), top)]
}

// dnsSummaryRow is one row of a summary query: the totals, or one stored spelling of
// a domain under its cleaned name.
type dnsSummaryRow struct {
	kind       int64
	domain     string
	n, blocked int64
}

func scanDNSRow(row rowScanner) (dnsSummaryRow, error) {
	var (
		kind, n, blocked sql.NullInt64
		domain           sql.NullString
	)
	if err := row.Scan(&kind, &domain, &n, &blocked); err != nil {
		return dnsSummaryRow{}, err
	}
	return dnsSummaryRow{
		kind:    kind.Int64,
		domain:  domainName(domain.String),
		n:       n.Int64,
		blocked: blocked.Int64,
	}, nil
}

// domainName returns stored text as the name a domain is counted and shown
// under: cleaned, in lower case and without the trailing dot of a fully
// qualified name, since DNS treats those spellings as one name. It is capped
// last, because changing case can change the length of a character.
func domainName(stored string) string {
	name := strings.ToLower(cleanText(stored, len(stored)))
	return cleanText(strings.TrimSuffix(name, "."), maxDomainLen)
}
