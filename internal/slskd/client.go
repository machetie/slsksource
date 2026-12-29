// Package slskd is a small client for the slskd REST API (the parts the
// plugin needs: search, enqueue a download, read its state, daemon state).
package slskd

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"
)

// ErrBusy is slskd refusing a request because too many came at once.
var ErrBusy = errors.New("slskd is busy")

// ErrUnreachable is slskd not answering at all: nothing reached Soulseek.
var ErrUnreachable = errors.New("slskd is not answering")

// ErrNotConnected is slskd refusing a request because it is not connected and
// logged in to the Soulseek server (HTTP 409): nothing reached Soulseek.
var ErrNotConnected = errors.New("slskd is not connected to Soulseek")

// ErrNotStarted marks the failure of a search's initial POST, whatever the
// cause (it wraps it, so errors.Is still finds ErrBusy, ErrUnreachable or
// ErrNotConnected): slskd did not accept the search, so nothing reached
// Soulseek. It is never returned when the POST ended by timeout or a cancelled
// context, since slskd may have accepted the search by then.
var ErrNotStarted = errors.New("slskd did not start the search")

// ErrNotEnqueued is slskd accepting a download request yet enqueueing no file
// from it: no transfer exists and none will start.
var ErrNotEnqueued = errors.New("slskd enqueued nothing")

// said is the start of an error body, on one line, for an error message.
func said(raw []byte) string {
	t := strings.Join(strings.Fields(strings.Trim(string(raw), "\" \t\r\n")), " ")
	if len(t) > 160 {
		cut := 160
		for cut > 0 && !utf8.RuneStart(t[cut]) { // never cut a character in two
			cut--
		}
		t = t[:cut]
	}
	if t == "" {
		return ""
	}
	return ": " + t
}

type Client struct {
	Base string
	Key  string
	HTTP *http.Client
}

func New(base, key string) *Client {
	return &Client{Base: strings.TrimRight(base, "/"), Key: key, HTTP: &http.Client{Timeout: 20 * time.Second}}
}

// File is one file of a search response. Filename is the remote path as the
// sharing user names it (backslash separated).
type File struct {
	Filename   string `json:"filename"`
	Size       int64  `json:"size"`
	BitRate    int    `json:"bitRate"`
	BitDepth   int    `json:"bitDepth"`
	SampleRate int    `json:"sampleRate"`
	Length     int    `json:"length"` // seconds
	// IsVariableBitRate is set by slskd when the file's bit rate varies.
	IsVariableBitRate bool `json:"isVariableBitRate"`
}

// Response is one user's answer to a search.
type Response struct {
	Username          string `json:"username"`
	HasFreeUploadSlot bool   `json:"hasFreeUploadSlot"`
	UploadSpeed       int64  `json:"uploadSpeed"`
	QueueLength       int    `json:"queueLength"`
	Files             []File `json:"files"`
}

type searchState struct {
	State         string `json:"state"`
	IsComplete    bool   `json:"isComplete"`
	ResponseCount int    `json:"responseCount"`
}

// Transfer is one download as slskd reports it.
type Transfer struct {
	ID               string `json:"id"`
	Filename         string `json:"filename"`
	Size             int64  `json:"size"`
	State            string `json:"state"`
	BytesTransferred int64  `json:"bytesTransferred"`
	RequestedAt      string `json:"requestedAt"`
	EnqueuedAt       string `json:"enqueuedAt"`
}

// asked is when the transfer was requested, zero when slskd does not say.
func (t Transfer) asked() time.Time {
	for _, v := range []string{t.RequestedAt, t.EnqueuedAt} {
		for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05.9999999"} {
			if at, err := time.Parse(layout, v); err == nil {
				return at
			}
		}
	}
	return time.Time{}
}

func (t Transfer) Done() bool      { return strings.Contains(t.State, "Completed") }
func (t Transfer) Succeeded() bool { return strings.Contains(t.State, "Succeeded") }

func (c *Client) do(ctx context.Context, method, path string, body, out any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.Base+"/api/v0"+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("X-API-Key", c.Key)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrUnreachable, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if resp.StatusCode == http.StatusTooManyRequests {
		return fmt.Errorf("slskd answered 429 to %s %s: %w", method, path, ErrBusy)
	}
	// Only the search routes answer 409 for "not logged in"; elsewhere a 409
	// is an ordinary refusal.
	if resp.StatusCode == http.StatusConflict && strings.HasPrefix(path, "/searches") {
		return fmt.Errorf("slskd answered 409 to %s %s%s: %w", method, path, said(raw), ErrNotConnected)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		// Outside the search routes slskd reports "not logged in" as a 500
		// carrying the Soulseek client's own words.
		// (the body is that sentence and nothing before it: no name a user
		// chose can stand in for it).
		if resp.StatusCode == http.StatusInternalServerError && notLoggedIn(raw) {
			return fmt.Errorf("slskd answered %d to %s %s%s: %w", resp.StatusCode, method, path, said(raw), ErrNotConnected)
		}
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			return fmt.Errorf("slskd answered %d to %s %s: the API key is wrong or not allowed (check the slskd API key in the plugin settings, or SLSKSOURCE_SLSKD_API_KEY)", resp.StatusCode, method, path)
		}
		return fmt.Errorf("slskd answered %d to %s %s%s", resp.StatusCode, method, path, said(raw))
	}
	if out == nil || len(raw) == 0 {
		return nil
	}
	if keep, ok := out.(*json.RawMessage); ok {
		*keep = append((*keep)[:0], raw...) // the caller reads it, whatever it is
		return nil
	}
	return json.Unmarshal(raw, out)
}

// Search runs one search and returns its responses once slskd calls it
// complete, or what it has when ctx ends. quiet is how long slskd waits
// without a new response before it calls the search complete.
func (c *Client) Search(ctx context.Context, text string, quiet time.Duration, responseLimit int) ([]Response, error) {
	id := newID()
	body := map[string]any{
		"id": id, "searchText": text, "searchTimeout": quiet.Milliseconds(),
		"responseLimit": responseLimit, "filterResponses": false,
	}
	err := c.do(ctx, http.MethodPost, "/searches", body, nil)
	// slskd refuses a search with 429 when too many were started in a short
	// while; a moment later it takes it.
	for try := 0; err != nil && errors.Is(err, ErrBusy) && try < 3 && ctx.Err() == nil; try++ {
		select {
		case <-ctx.Done():
		case <-time.After(700 * time.Millisecond):
		}
		err = c.do(ctx, http.MethodPost, "/searches", body, nil)
	}
	if err != nil {
		if endedByTime(ctx, err) {
			// slskd may have registered the search before we gave up: stop it,
			// and do not claim that it never started.
			go c.forget(id)
			return nil, err
		}
		return nil, fmt.Errorf("%w: %w", ErrNotStarted, err)
	}
	// The search is ours alone: remove it from slskd's list when we are done.
	defer func() {
		dctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = c.do(dctx, http.MethodDelete, "/searches/"+id, nil, nil)
	}()
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return c.stopAndCollect(id)
		case <-tick.C:
		}
		var st searchState
		if err := c.do(ctx, http.MethodGet, "/searches/"+id, nil, &st); err != nil {
			if ctx.Err() != nil {
				return c.stopAndCollect(id)
			}
			return nil, err
		}
		if st.IsComplete || strings.Contains(st.State, "Completed") {
			out, err := c.responses(id)
			if err != nil || len(out) > 0 {
				return out, err
			}
			// slskd calls a search complete a moment before its responses can
			// be read, and a failed finalize can leave a completed search with
			// none yet. Give it a moment to finish before believing an empty
			// result: a search that had answers must not read as zero.
			for i := 0; i < 10; i++ {
				select {
				case <-ctx.Done():
					return c.stopAndCollect(id)
				case <-time.After(200 * time.Millisecond):
				}
				var again searchState
				if err := c.do(ctx, http.MethodGet, "/searches/"+id, nil, &again); err != nil {
					break
				}
				out, err = c.responses(id)
				if err != nil || len(out) > 0 {
					return out, err
				}
			}
			return out, err
		}
	}
}

// endedByTime reports a call that got no answer because of a timeout or a
// cancelled context, where slskd may or may not have carried the request out.
// An answer of slskd (429, 409, 500...) is a refusal, never this.
func endedByTime(ctx context.Context, err error) bool {
	if !errors.Is(err, ErrUnreachable) {
		return false
	}
	var ne net.Error
	return ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) ||
		(errors.As(err, &ne) && ne.Timeout())
}

// forget stops and removes a search that may be running in slskd, best effort.
func (c *Client) forget(id string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = c.do(ctx, http.MethodPut, "/searches/"+id, nil, nil)
	_ = c.do(ctx, http.MethodDelete, "/searches/"+id, nil, nil)
}

// stopAndCollect ends a search that is still running and returns what it
// found: slskd hands out a search's responses only once the search is over.
func (c *Client) stopAndCollect(id string) ([]Response, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	_ = c.do(ctx, http.MethodPut, "/searches/"+id, nil, nil)
	// slskd calls the search complete a moment before its responses can be
	// read: while it counts responses and hands out none, ask again.
	var out []Response
	var err error
	for i := 0; i < 14; i++ {
		time.Sleep(200 * time.Millisecond)
		var st searchState
		if serr := c.do(ctx, http.MethodGet, "/searches/"+id, nil, &st); serr != nil {
			break
		}
		if !st.IsComplete && !strings.Contains(st.State, "Completed") {
			continue
		}
		out, err = c.responses(id)
		if err != nil || len(out) > 0 || st.ResponseCount == 0 {
			return out, err
		}
	}
	return c.responses(id)
}

func (c *Client) responses(id string) ([]Response, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var out []Response
	err := c.do(ctx, http.MethodGet, "/searches/"+id+"/responses", nil, &out)
	return out, err
}

// Download asks slskd to fetch one file from a user.
//
// slskd answers 201 with what it enqueued and what it could not; a request it
// accepted without enqueueing the file is ErrNotEnqueued, since no transfer
// will ever appear for it.
func (c *Client) Download(ctx context.Context, user, filename string, size int64) error {
	var out struct {
		Enqueued []json.RawMessage `json:"enqueued"`
		Failed   []json.RawMessage `json:"failed"`
	}
	var raw json.RawMessage
	if err := c.do(ctx, http.MethodPost, "/transfers/downloads/"+url.PathEscape(user), []map[string]any{{"filename": filename, "size": size}}, &raw); err != nil {
		return err
	}
	// An older slskd answers with no body, or one of another shape: trust it.
	if len(raw) == 0 || json.Unmarshal(raw, &out) != nil || (out.Enqueued == nil && out.Failed == nil) {
		return nil
	}
	if len(out.Enqueued) == 0 {
		// slskd passes over a file it already has queued or arriving from
		// this user (it lists it under failed, as "already in progress",
		// which 0.26.2 serialises as {}). That transfer is the attempt; the
		// user was not asked twice. A real refusal leaves a completed record.
		tr, ok, err := c.Transfer(ctx, user, filename)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			// The record could not be read: whether the file is queued is
			// unknown, which is not a refusal by the uploader. Network
			// failures already wrap ErrUnreachable, so Start blames no one.
			return fmt.Errorf("slskd could not say whether the download from %s is queued: %w", user, err)
		}
		if ok && !tr.Done() {
			return nil
		}
	}
	if len(out.Enqueued) == 0 {
		var why []byte
		for _, f := range out.Failed {
			why = append(append(why, f...), ' ')
		}
		return fmt.Errorf("%w from %s%s", ErrNotEnqueued, user, said(why))
	}
	return nil
}

// Transfer is the newest download of filename from user; ok is false when
// slskd knows none.
func (c *Client) Transfer(ctx context.Context, user, filename string) (Transfer, bool, error) {
	var out struct {
		Directories []struct {
			Files []Transfer `json:"files"`
		} `json:"directories"`
	}
	if err := c.do(ctx, http.MethodGet, "/transfers/downloads/"+url.PathEscape(user), nil, &out); err != nil {
		return Transfer{}, false, err
	}
	var found Transfer
	ok := false
	for _, d := range out.Directories {
		for _, f := range d.Files {
			// slskd keeps a record per request, in no promised order: the
			// newest one is the transfer in hand (the later in the list when
			// the times do not tell).
			if f.Filename == filename && (!ok || !f.asked().Before(found.asked())) {
				found, ok = f, true
			}
		}
	}
	return found, ok, nil
}

// Cancel stops the newest download of filename from user and removes its
// record, so that no request is left standing with the uploader. A transfer
// slskd does not know is not an error.
func (c *Client) Cancel(ctx context.Context, user, filename string) error {
	tr, ok, err := c.Transfer(ctx, user, filename)
	if err != nil || !ok || tr.ID == "" {
		return err
	}
	path := "/transfers/downloads/" + url.PathEscape(user) + "/" + url.PathEscape(tr.ID)
	if !tr.Done() {
		// Without remove=true, slskd cancels a transfer that is under way.
		if err := c.do(ctx, http.MethodDelete, path, nil, nil); err != nil {
			return err
		}
	}
	return c.do(ctx, http.MethodDelete, path+"?remove=true", nil, nil)
}

// LoggedIn reports whether slskd is connected and logged in to Soulseek.
func (c *Client) LoggedIn(ctx context.Context) (bool, string, error) {
	var out struct {
		Server struct {
			State      string `json:"state"`
			IsLoggedIn bool   `json:"isLoggedIn"`
		} `json:"server"`
	}
	if err := c.do(ctx, http.MethodGet, "/application", nil, &out); err != nil {
		return false, "", err
	}
	return out.Server.IsLoggedIn, out.Server.State, nil
}

func newID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	h := hex.EncodeToString(b[:])
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32]
}

// notLoggedIn is whether a 500's body is the Soulseek client's "not logged
// in" sentence: bare, quoted, or as the message of a JSON object.
func notLoggedIn(raw []byte) bool {
	text := strings.TrimLeft(string(raw), "\ufeff \t\r\n")
	if strings.HasPrefix(text, "{") {
		var body struct {
			Message string `json:"message"`
		}
		if json.Unmarshal([]byte(text), &body) != nil {
			return false
		}
		text = body.Message
	}
	return strings.HasPrefix(strings.TrimLeft(text, "\" \t\r\n"), "The server connection must be connected and logged in")
}
