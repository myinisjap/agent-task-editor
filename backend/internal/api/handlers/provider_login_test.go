package handlers

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"nhooyr.io/websocket"
)

type fakeLogin struct {
	signedIn bool
	attached int
}

func (f *fakeLogin) Attach(context.Context, string, string, *websocket.Conn) (int, bool, error) {
	f.attached++
	return 0, true, nil
}
func (f *fakeLogin) Stop(string) bool            { return false }
func (f *fakeLogin) AlreadySignedIn(string) bool { return f.signedIn }

func loginFrames(t *testing.T, f *fakeLogin, query string) []string {
	t.Helper()
	h := NewProviderLoginHandler(nil, f, false, "")
	r := chi.NewRouter()
	r.Get("/providers/{provider}/login", h.Terminal)
	srv := httptest.NewServer(r)
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/providers/antigravity/login"+query, nil)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for {
		typ, data, err := c.Read(ctx)
		if err != nil {
			return out
		}
		if typ == websocket.MessageText {
			out = append(out, string(data))
		}
	}
}

func TestProviderLogin_AlreadySignedInSkipsAttach(t *testing.T) {
	f := &fakeLogin{signedIn: true}
	got := loginFrames(t, f, "")
	if len(got) != 1 || !strings.Contains(got[0], `"already_signed_in":true`) || f.attached != 0 {
		t.Fatalf("frames=%v attached=%d", got, f.attached)
	}
}

func TestProviderLogin_ReauthAttaches(t *testing.T) {
	f := &fakeLogin{signedIn: true}
	got := loginFrames(t, f, "?reauth=1")
	if f.attached != 1 || len(got) != 1 || strings.Contains(got[0], "already_signed_in") {
		t.Fatalf("frames=%v attached=%d", got, f.attached)
	}
}
