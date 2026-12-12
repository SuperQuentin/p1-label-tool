// Package server is the cloud job queue of the P1 labels: clients queue labels over
// HTTP, the server renders them (templates + render + p1.BuildJob) and keeps the finished
// job bytes in SQLite, and the printer (the ESP32 BLE relay) fetches them one by one.
// It imports no Wails and no Windows-only code, so it builds as one static Linux binary.
package server

import (
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// MinTokenLen is the shortest token the server accepts.
const MinTokenLen = 24

// Config is the server configuration, read from the environment by ParseConfig.
type Config struct {
	DataDir        string            // P1_DATA_DIR, default /data
	Domain         string            // P1_DOMAIN: serve HTTPS with autocert on 443 (+ 80)
	Addr           string            // P1_ADDR, default :8080 (plain HTTP, behind a reverse proxy)
	PrinterTokens  map[string]string // printer id -> token
	ClientTokens   map[string]string // client name -> token
	AckTimeout     time.Duration     // P1_ACK_TIMEOUT_MIN, default 10 minutes
	Retention      time.Duration     // P1_RETENTION_DAYS, finished jobs are deleted after this (default 30 days)
	Location       *time.Location    // P1_TIMEZONE, for {date} and {time} (default UTC)
	MaxPendingJobs int               // jobs waiting or sent per printer
}

var idRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// ValidID reports whether s is usable as a printer id or client name.
func ValidID(s string) bool { return idRE.MatchString(s) }

func parseTokens(env, value string) (map[string]string, error) {
	out := map[string]string{}
	seen := map[string]bool{}
	for _, part := range strings.Split(value, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		id, tok, ok := strings.Cut(part, ":")
		if !ok {
			return nil, fmt.Errorf("%s: an entry must look like name:token", env)
		}
		id, tok = strings.TrimSpace(id), strings.TrimSpace(tok)
		if !ValidID(id) {
			return nil, fmt.Errorf("%s: %q is not a valid name (letters, digits, . _ -, at most 64)", env, id)
		}
		if len(tok) < MinTokenLen {
			// The token itself is never part of the message.
			return nil, fmt.Errorf("%s: the token of %q is shorter than %d characters (generate one with: openssl rand -hex 32)", env, id, MinTokenLen)
		}
		if strings.ContainsAny(tok, " \t\r\n") {
			return nil, fmt.Errorf("%s: the token of %q contains whitespace", env, id)
		}
		if _, dup := out[id]; dup {
			return nil, fmt.Errorf("%s: %q is listed twice", env, id)
		}
		if seen[tok] {
			return nil, fmt.Errorf("%s: two entries share the same token", env)
		}
		seen[tok] = true
		out[id] = tok
	}
	return out, nil
}

// ParseConfig reads the configuration from getenv (os.Getenv in main). It refuses a
// configuration without tokens, or with a token that is too short.
func ParseConfig(getenv func(string) string) (Config, error) {
	c := Config{DataDir: "/data", Addr: ":8080", AckTimeout: 10 * time.Minute,
		Retention: 30 * 24 * time.Hour, Location: time.UTC, MaxPendingJobs: 500}
	if v := getenv("P1_DATA_DIR"); v != "" {
		c.DataDir = v
	}
	if v := getenv("P1_ADDR"); v != "" {
		c.Addr = v
	}
	c.Domain = strings.ToLower(strings.TrimSpace(getenv("P1_DOMAIN")))
	if strings.ContainsAny(c.Domain, " /:") {
		return c, errors.New("P1_DOMAIN must be a bare host name (no scheme, port or path)")
	}
	var err error
	if c.PrinterTokens, err = parseTokens("P1_PRINTER_TOKENS", getenv("P1_PRINTER_TOKENS")); err != nil {
		return c, err
	}
	if c.ClientTokens, err = parseTokens("P1_CLIENT_TOKENS", getenv("P1_CLIENT_TOKENS")); err != nil {
		return c, err
	}
	if len(c.PrinterTokens) == 0 {
		return c, errors.New("P1_PRINTER_TOKENS is empty: configure at least one printer (id:token)")
	}
	if len(c.ClientTokens) == 0 {
		return c, errors.New("P1_CLIENT_TOKENS is empty: configure at least one client (name:token)")
	}
	all := map[string]bool{}
	for _, m := range []map[string]string{c.PrinterTokens, c.ClientTokens} {
		for _, t := range m {
			if all[t] {
				return c, errors.New("a printer token and a client token are identical: use distinct tokens")
			}
			all[t] = true
		}
	}
	if v := getenv("P1_ACK_TIMEOUT_MIN"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 24*60 {
			return c, errors.New("P1_ACK_TIMEOUT_MIN must be a number of minutes between 1 and 1440")
		}
		c.AckTimeout = time.Duration(n) * time.Minute
	}
	if v := getenv("P1_RETENTION_DAYS"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 3650 {
			return c, errors.New("P1_RETENTION_DAYS must be a number of days between 1 and 3650")
		}
		c.Retention = time.Duration(n) * 24 * time.Hour
	}
	if v := getenv("P1_TIMEZONE"); v != "" {
		if c.Location, err = time.LoadLocation(v); err != nil {
			return c, fmt.Errorf("P1_TIMEZONE: %v", err)
		}
	}
	return c, nil
}

// PrinterIDs lists the configured printers, sorted.
func (c Config) PrinterIDs() []string {
	ids := make([]string, 0, len(c.PrinterTokens))
	for id := range c.PrinterTokens {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// principal is who made a request.
type principal struct {
	client bool   // a client (true) or a printer (false)
	id     string // client name or printer id
}

type tokenEntry struct {
	p      principal
	digest [sha256.Size]byte
}

// authenticator maps a bearer token to its owner. Every configured token is compared, with
// subtle.ConstantTimeCompare on SHA-256 digests (equal length, no early exit).
type authenticator struct{ entries []tokenEntry }

func newAuthenticator(c Config) *authenticator {
	a := &authenticator{}
	for id, t := range c.PrinterTokens {
		a.entries = append(a.entries, tokenEntry{principal{false, id}, sha256.Sum256([]byte(t))})
	}
	for id, t := range c.ClientTokens {
		a.entries = append(a.entries, tokenEntry{principal{true, id}, sha256.Sum256([]byte(t))})
	}
	return a
}

func (a *authenticator) lookup(token string) (principal, bool) {
	d := sha256.Sum256([]byte(token))
	var found principal
	ok := 0
	for _, e := range a.entries {
		if subtle.ConstantTimeCompare(d[:], e.digest[:]) == 1 {
			found, ok = e.p, 1
		}
	}
	return found, ok == 1
}
