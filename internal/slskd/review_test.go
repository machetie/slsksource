package slskd

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func recs(t *testing.T, files ...string) *Client {
	body := `{"username":"u","directories":[{"directory":"d","files":[` + strings.Join(files, ",") + `]}]}`
	return serverAnswering(t, 200, body)
}

func rec(state, req, enq string) string {
	return fmt.Sprintf(`{"filename":"a\\b.flac","state":%q,"requestedAt":%q,"enqueuedAt":%q}`, state, req, enq)
}

func TestZDTransferNewest(t *testing.T) {
	cases := []struct {
		name  string
		files []string
		want  string
	}{
		{"net 7 digits no zone, newest last", []string{rec("old", "2025-05-01T12:00:00.1234567", ""), rec("new", "2025-05-01T12:00:05.1234567", "")}, "new"},
		{"newest first", []string{rec("new", "2025-05-01T12:00:05.1234567", ""), rec("old", "2025-05-01T12:00:00.1234567", "")}, "new"},
		{"Z", []string{rec("new", "2025-05-01T12:00:05.1234567Z", ""), rec("old", "2025-05-01T12:00:00Z", "")}, "new"},
		{"offset", []string{rec("new", "2025-05-01T12:00:05.12+02:00", ""), rec("old", "2025-05-01T12:00:00+02:00", "")}, "new"},
		{"equal: later in list wins", []string{rec("first", "2025-05-01T12:00:00", ""), rec("second", "2025-05-01T12:00:00", "")}, "second"},
		{"none have times: later wins", []string{rec("first", "", ""), rec("second", "", "")}, "second"},
		{"timed beats untimed (untimed last)", []string{rec("timed", "2025-05-01T12:00:00", ""), rec("untimed", "", "")}, "timed"},
		{"enqueuedAt only", []string{rec("new", "", "2025-05-01T12:00:05"), rec("old", "", "2025-05-01T12:00:00")}, "new"},
		{"mixed fields: old has requestedAt, new only enqueuedAt", []string{rec("old", "2025-05-01T12:00:00", ""), rec("new", "", "2025-05-01T12:00:09")}, "new"},
		{".NET min value", []string{rec("real", "2025-05-01T12:00:00", ""), rec("unset", "0001-01-01T00:00:00", "")}, "real"},
		{"mixed zone styles (unzoned vs Z, same instant+1s)", []string{rec("old", "2025-05-01T12:00:00", ""), rec("new", "2025-05-01T12:00:01Z", "")}, "new"},
		{"requestedAt equal, enqueuedAt differs: later in list wins even if older", []string{rec("newer-enq", "2025-05-01T12:00:00", "2025-05-01T12:00:09"), rec("older-enq", "2025-05-01T12:00:00", "2025-05-01T12:00:01")}, "older-enq"},
	}
	for _, c := range cases {
		tr, ok, err := recs(t, c.files...).Transfer(context.Background(), "u", `a\b.flac`)
		if err != nil || !ok || tr.State != c.want {
			t.Errorf("%s: got %q ok=%v err=%v want %q", c.name, tr.State, ok, err, c.want)
		}
	}
	// several directories
	body := `{"directories":[{"files":[` + rec("dir2-new", "2025-05-01T12:00:09", "") + `]},{"files":[` + rec("dir1-old", "2025-05-01T12:00:00", "") + `]}]}`
	tr, ok, _ := serverAnswering(t, 200, body).Transfer(context.Background(), "u", `a\b.flac`)
	if !ok || tr.State != "dir2-new" {
		t.Errorf("directories: %q", tr.State)
	}
	// no match / 404
	_, ok, err := serverAnswering(t, 404, "").Transfer(context.Background(), "u", `a\b.flac`)
	t.Logf("404: ok=%v err=%v", ok, err)
}

func TestZDStatusMapping(t *testing.T) {
	for _, code := range []int{409, 429, 404, 500, 503} {
		c := serverAnswering(t, code, `"x"`)
		e1 := c.Download(context.Background(), "u", "a", 1)
		_, _, e2 := c.Transfer(context.Background(), "u", "a")
		_, e3 := c.Search(context.Background(), "x", 10, 10)
		t.Logf("%d: Download busy=%v notconn=%v | Transfer busy=%v notconn=%v | Search notconn=%v", code,
			errors.Is(e1, ErrBusy), errors.Is(e1, ErrNotConnected), errors.Is(e2, ErrBusy), errors.Is(e2, ErrNotConnected), errors.Is(e3, ErrNotConnected))
	}
}

func TestZDDownloadBodies(t *testing.T) {
	for _, b := range []string{
		`{"enqueued":[{"id":"1"}],"failed":["x"]}`, `{"enqueued":[],"failed":[]}`, `{"Enqueued":[],"Failed":["Rejected.flac"]}`,
		`{"enqueued":null,"failed":null}`, `null`, `{}`, `[]`, `"ok"`, ``, `{"enqueued":[]}`, `{"failed":["a"]}`, `not json`,
	} {
		err := serverAnswering(t, 201, b).Download(context.Background(), "u", "a", 1)
		t.Logf("body %-45q -> %v", b, err)
	}
	// 200 and 202 and 204
	for _, code := range []int{200, 202, 204} {
		err := serverAnswering(t, code, ``).Download(context.Background(), "u", "a", 1)
		t.Logf("code %d empty -> %v", code, err)
	}
}
