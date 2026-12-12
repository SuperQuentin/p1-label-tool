// Package cloud is the desktop side of the cloud printer: an HTTP client for p1server
// (cmd/p1server). A label is not printed from here: it is described (template, fields,
// copies) and queued on the server, which renders it with its own profile of the printer.
// Printer implements the printer side of internal/queue, so the print queue works the same
// way (one item at a time, pause on an error, resume).
package cloud

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"p1labelstudio/internal/link"
	"p1labelstudio/internal/p1"
)

// Timeout bounds every request to the server.
const Timeout = 20 * time.Second

// maxResponse bounds what is read from the server.
const maxResponse = 1 << 20

var printerRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// Request is the body of POST /jobs on the server.
type Request struct {
	Printer  string            `json:"printer"`
	Template json.RawMessage   `json:"template"` // a template name, or a whole template
	Fields   map[string]string `json:"fields"`
	Copies   int               `json:"copies"`
}

// ValidateURL checks the server address: https, or http only for localhost (development).
// It returns the address without a trailing slash.
func ValidateURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errors.New("Enter the address of the cloud server.")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.Hostname() == "" {
		return "", errors.New("The cloud server address is not a valid URL (like https://labels.example.com).")
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("The cloud server address must not contain a user, a query or a fragment.")
	}
	switch u.Scheme {
	case "https":
	case "http":
		if !isLocalhost(u.Hostname()) {
			return "", errors.New("The cloud server address must use https (http is only allowed for localhost).")
		}
	default:
		return "", errors.New("The cloud server address must start with https://.")
	}
	return strings.TrimRight(u.String(), "/"), nil
}

func isLocalhost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// ValidatePrinter checks a printer id.
func ValidatePrinter(id string) error {
	if !printerRE.MatchString(id) {
		return errors.New("Enter the printer id of the cloud server (letters, digits, . _ -).")
	}
	return nil
}

// Client talks to one printer profile of one server.
type Client struct {
	base    string
	token   string
	printer string
	http    *http.Client
}

// NewClient validates the connection settings. h may be nil.
func NewClient(rawURL, token, printer string, h *http.Client) (*Client, error) {
	base, err := ValidateURL(rawURL)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(token) == "" {
		return nil, errors.New("Enter the client token of the cloud server.")
	}
	if err := ValidatePrinter(printer); err != nil {
		return nil, err
	}
	if h == nil {
		h = &http.Client{Timeout: Timeout}
	}
	// A redirect would carry the token to wherever it points: the exact address is required.
	c := *h
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &Client{base: base, token: strings.TrimSpace(token), printer: printer, http: &c}, nil
}

func perr(err error, format string, a ...any) *link.PrinterError {
	return &link.PrinterError{Msg: fmt.Sprintf(format, a...), Err: err}
}

func (c *Client) do(ctx context.Context, method, path string, body []byte) ([]byte, error) {
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, rd)
	if err != nil {
		return nil, perr(err, "Bad cloud server address: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		// The error text holds the URL, never the token (it is in a header).
		return nil, perr(err, "Could not reach the cloud server: %v", err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(io.LimitReader(resp.Body, maxResponse))
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return out, nil
	}
	var e struct {
		Error string `json:"error"`
	}
	_ = json.Unmarshal(out, &e)
	switch {
	case resp.StatusCode == 401:
		return nil, perr(nil, "The cloud server refused the token. Check the client token in the settings.")
	case resp.StatusCode == 403:
		return nil, perr(nil, "The cloud server says this token cannot do that (is it a client token, not a printer token?).")
	case resp.StatusCode >= 300 && resp.StatusCode < 400:
		return nil, perr(nil, "The cloud server redirected the request. Use its exact https address.")
	case e.Error != "":
		return nil, perr(nil, "The cloud server refused the label: %s", e.Error)
	}
	return nil, perr(nil, "The cloud server answered %s.", resp.Status)
}

// Submit queues one label (a JSON Request) on the server.
func (c *Client) Submit(ctx context.Context, body []byte) error {
	_, err := c.do(ctx, http.MethodPost, "/jobs", body)
	return err
}

// PutSettings replaces the label settings of the server's profile of the printer. What
// only matters on this PC (how it reaches a printer, and the cloud connection with its
// token) is never sent.
func (c *Client) PutSettings(ctx context.Context, s p1.Settings) error {
	s.Connection, s.MAC, s.Channel, s.ComPort = "", "", 0, ""
	s.CloudURL, s.CloudToken, s.CloudPrinter = "", "", ""
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	_, err = c.do(ctx, http.MethodPut, "/printers/"+url.PathEscape(c.printer)+"/settings", b)
	return err
}

// Printer sends the queue's jobs to a cloud server. A "job" here is the JSON Request of
// one label (the app builds it instead of the printer bytes). It implements queue.Printer.
type Printer struct {
	// HTTP is the client to use (nil = a client with Timeout).
	HTTP *http.Client

	mu     sync.Mutex
	client *Client
	key    [3]string
}

func (p *Printer) clientFor(s p1.Settings) (*Client, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	k := [3]string{s.CloudURL, s.CloudToken, s.CloudPrinter}
	if p.client != nil && k == p.key {
		return p.client, nil
	}
	c, err := NewClient(s.CloudURL, s.CloudToken, s.CloudPrinter, p.HTTP)
	if err != nil {
		return nil, perr(err, "%s", err.Error())
	}
	p.client, p.key = c, k
	return c, nil
}

// PrintJobs queues each request on the server, in order.
func (p *Printer) PrintJobs(s p1.Settings, jobs [][]byte, progress link.Progress) error {
	c, err := p.clientFor(s)
	if err != nil {
		return err
	}
	for i, j := range jobs {
		ctx, cancel := context.WithTimeout(context.Background(), Timeout)
		err := c.Submit(ctx, j)
		cancel()
		if err != nil {
			return err
		}
		if progress != nil {
			progress(i+1, len(jobs))
		}
	}
	return nil
}
