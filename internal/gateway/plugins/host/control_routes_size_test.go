package host

import (
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

type controlReadProbe struct {
	*strings.Reader
	sizes  []int
	closed int
}

func (p *controlReadProbe) Read(buf []byte) (int, error) {
	p.sizes = append(p.sizes, len(buf))
	return p.Reader.Read(buf)
}

func (p *controlReadProbe) Close() error {
	p.closed++
	return nil
}

func TestControlRoutesReadSize(t *testing.T) {
	app := loadControlRoutes(t, `app.post("/",async c=>c.text(await c.req.text()))`)
	for _, tc := range []struct {
		length int64
		want   []int
	}{
		{7, []int{7, 7}},
		{1, []int{1, 1, 32768, 32768}},
		{-1, []int{32768, 32768}},
		{0, []int{32768, 32768}},
		{1 << 40, []int{32768, 32768}},
	} {
		body := &controlReadProbe{Reader: strings.NewReader("payload")}
		r := httptest.NewRequest("POST", "https://test.invalid/api/plugins/demo/ext/", body)
		r.ContentLength = tc.length
		response, err := app.Prepare(r, object("user", object()))
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		response.ServeHTTP(w, r)
		if w.Body.String() != "payload" || !slices.Equal(body.sizes, tc.want) || body.closed != 1 {
			t.Fatalf("length=%d body=%q reads=%v want %v closes=%d", tc.length, w.Body, body.sizes, tc.want, body.closed)
		}
	}
}
