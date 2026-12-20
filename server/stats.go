package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"log"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// The AI and search tokens match the list in the sibling project federated-cloud-platform.
var (
	aiAgents = []string{"GPTBot", "ChatGPT-User", "OAI-SearchBot", "ClaudeBot", "Claude-User",
		"Claude-SearchBot", "PerplexityBot", "Perplexity-User", "MistralAI-User", "CCBot",
		"meta-externalagent", "Amazonbot", "Bytespider"}
	searchBots = []string{"Googlebot", "bingbot", "DuckDuckBot", "Applebot", "YandexBot", "Baiduspider"}
	otherBot   = regexp.MustCompile(`(?i)bot|crawl|spider|headless`)
	countryRe  = regexp.MustCompile(`^[A-Z]{2}$`)
)

// classifyClient sorts a User-Agent into person, ai or bot.
func classifyClient(userAgent string) (kind, name string) {
	if userAgent == "" {
		return "bot", "unknown"
	}
	lower := strings.ToLower(userAgent)
	for _, token := range aiAgents {
		if strings.Contains(lower, strings.ToLower(token)) {
			return "ai", token
		}
	}
	for _, token := range searchBots {
		if strings.Contains(lower, strings.ToLower(token)) {
			return "bot", token
		}
	}
	// CUBOT is a phone brand.
	if otherBot.MatchString(strings.ReplaceAll(lower, "cubot", "")) {
		return "bot", "other"
	}
	return "person", ""
}

// hashVisitor is keyed: a plain hash of an IPv4 address can be reversed by trying every address.
func hashVisitor(key []byte, ip string) string {
	if len(key) == 0 || ip == "" {
		return ""
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(ip))
	return hex.EncodeToString(mac.Sum(nil))
}

// clientIP is the address that Cloudflare names. Anything but an address is ignored: the value becomes a key in memory.
func clientIP(r *http.Request) string {
	if addr, err := netip.ParseAddr(strings.TrimSpace(r.Header.Get("CF-Connecting-IP"))); err == nil {
		return addr.WithZone("").String()
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// countryOf reads the header of the Cloudflare proxy. XX (unknown) and other values give an empty string.
func countryOf(r *http.Request) string {
	c := r.Header.Get("CF-IPCountry")
	if c == "XX" || !countryRe.MatchString(c) {
		return ""
	}
	return c
}

// referrerHost keeps only the host name of the referring page, and nothing for our own host.
func referrerHost(referer, ownHost string) string {
	u, err := url.Parse(referer)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || len(u.Host) > 253 {
		return ""
	}
	if strings.EqualFold(u.Host, ownHost) {
		return ""
	}
	return strings.ToLower(u.Host)
}

type View struct {
	PageID                  int64
	Path, Kind, Name        string
	Country, Referrer, Hash string
	IPVersion               int
}

// ipVersion is 4 or 6, and 0 for an address that cannot be read.
func ipVersion(ip string) int {
	addr, err := netip.ParseAddr(ip)
	switch {
	case err != nil:
		return 0
	case addr.Unmap().Is4():
		return 4
	}
	return 6
}

func (s *Store) recordView(ctx context.Context, v View) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO views(ts, page_id, path, client_kind, client_name, country, referrer, visitor_hash, ip_version) VALUES ($1, $2, $3, $4, $5, $6, NULLIF($7, ''), NULLIF($8, ''), $9)`,
		s.now().Unix(), v.PageID, v.Path, v.Kind, v.Name, v.Country, v.Referrer, v.Hash, v.IPVersion)
	return err
}

// record counts one visitor view of a public page. A failed insert is logged and never fails the request.
func (a *App) record(r *http.Request, pageID int64) {
	kind, name := classifyClient(r.UserAgent())
	own := ""
	if u, err := url.Parse(a.cfg.Origin); err == nil {
		own = u.Host
	}
	err := a.store.recordView(r.Context(), View{
		PageID: pageID, Path: r.URL.Path, Kind: kind, Name: name, Country: countryOf(r),
		Referrer: referrerHost(r.Referer(), own), Hash: hashVisitor(a.cfg.IPHashKey, clientIP(r)), IPVersion: ipVersion(clientIP(r)),
	})
	if err != nil {
		log.Printf("record view: %v", err)
	}
}

type CountRow struct {
	Label string
	N     int
}

type StatsReport struct {
	Days              int
	Kinds             []KindRow // persons, AI services, robots, all
	Persons           KindRow
	Chart             Chart
	Pages, Countries  []CountRow
	Referrers, Agents []CountRow
	IPVersions        []CountRow
}

func (s *Store) rows(ctx context.Context, q string, args ...any) ([]CountRow, error) {
	rs, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	var out []CountRow
	for rs.Next() {
		var r CountRow
		if err := rs.Scan(&r.Label, &r.N); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rs.Err()
}

func (s *Store) statsReport(ctx context.Context, days int) (StatsReport, error) {
	rep := StatsReport{Days: days}
	from := s.now().Add(-time.Duration(days) * 24 * time.Hour).Unix()
	to := s.now().Unix()
	vs, err := s.db.QueryContext(ctx, `SELECT ts, COALESCE(visitor_hash, ''), client_kind FROM views WHERE ts >= $1 AND ts <= $2`, from, to)
	if err != nil {
		return rep, err
	}
	var rows []viewRow
	for vs.Next() {
		var r viewRow
		if err := vs.Scan(&r.TS, &r.Hash, &r.Kind); err != nil {
			vs.Close()
			return rep, err
		}
		rows = append(rows, r)
	}
	vs.Close()
	if err := vs.Err(); err != nil {
		return rep, err
	}
	rep.Kinds, rep.Chart = countViews(rows, s.now(), days)
	rep.Persons = rep.Kinds[0]
	if rep.Pages, err = s.rows(ctx, `
SELECT COALESCE(p.title, v.path), COUNT(*) AS n FROM views v LEFT JOIN pages p ON p.id = v.page_id
WHERE v.client_kind = 'person' AND v.ts >= $1 AND v.ts <= $2 GROUP BY v.page_id, p.title, v.path ORDER BY n DESC, 1 LIMIT 15`, from, to); err != nil {
		return rep, err
	}
	if rep.Countries, err = s.rows(ctx, `
SELECT country, COUNT(*) AS n FROM views WHERE client_kind = 'person' AND country <> '' AND ts >= $1 AND ts <= $2
GROUP BY country ORDER BY n DESC, 1 LIMIT 15`, from, to); err != nil {
		return rep, err
	}
	if rep.Referrers, err = s.rows(ctx, `
SELECT referrer, COUNT(*) AS n FROM views WHERE client_kind = 'person' AND referrer IS NOT NULL AND ts >= $1 AND ts <= $2
GROUP BY referrer ORDER BY n DESC, 1 LIMIT 15`, from, to); err != nil {
		return rep, err
	}
	if rep.IPVersions, err = s.rows(ctx, `
SELECT 'IPv' || ip_version, COUNT(*) FROM views WHERE client_kind = 'person' AND ip_version <> 0 AND ts >= $1 AND ts <= $2
GROUP BY ip_version ORDER BY ip_version`, from, to); err != nil {
		return rep, err
	}
	rep.Agents, err = s.rows(ctx, `
SELECT client_name, COUNT(*) AS n FROM views WHERE client_kind <> 'person' AND ts >= $1 AND ts <= $2
GROUP BY client_name ORDER BY n DESC, 1 LIMIT 15`, from, to)
	return rep, err
}

func (a *App) trashPage(w http.ResponseWriter, r *http.Request) {
	a.render(w, r, http.StatusOK, "trash", PageData{DocTitle: "Papierkorb – RaHoff", NoIndex: true})
}

func (a *App) usersPage(w http.ResponseWriter, r *http.Request) {
	a.render(w, r, http.StatusOK, "users", PageData{DocTitle: "Benutzer – RaHoff", NoIndex: true})
}

func (a *App) accountPage(w http.ResponseWriter, r *http.Request) {
	a.render(w, r, http.StatusOK, "account", PageData{DocTitle: "Mein Konto – RaHoff", NoIndex: true})
}

func (a *App) statsPage(w http.ResponseWriter, r *http.Request) {
	days, _ := strconv.Atoi(r.URL.Query().Get("tage"))
	if days != 1 && days != 7 && days != 90 {
		days = 30
	}
	rep, err := a.store.statsReport(r.Context(), days)
	if err != nil {
		http.Error(w, "internal server error", 500)
		return
	}
	a.render(w, r, http.StatusOK, "visitors", PageData{DocTitle: "Besucher – RaHoff", NoIndex: true, Stats: &rep})
}
