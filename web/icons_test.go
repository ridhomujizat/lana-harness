package web

import (
	"bytes"
	"encoding/json"
	"image"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ridhomujizat/lana-harness/internal/avatar"
)

func testPNG(t *testing.T, side int) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, side, side))); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func uploadIconForTest(t *testing.T, s *Server, cookie *http.Cookie, csrf string, data []byte) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	form := multipart.NewWriter(&buf)
	part, err := form.CreateFormFile("file", "icon.png")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write(data)
	_ = form.Close()
	req := settingsRequest(http.MethodPost, "/v1/icons", buf.String(), cookie, csrf)
	req.Header.Set("Content-Type", form.FormDataContentType())
	return serveAuth(s, req)
}

// Spec 100 REQ-PIN-004: an uploaded picture is stored by its content and
// served with a safe content type; anything else is refused.
func TestIconUpload(t *testing.T) {
	s, _, cookie, csrf := newT016AgentsServer(t, avatarTestConfig)
	picture := testPNG(t, 32)
	rr := uploadIconForTest(t, s, cookie, csrf, picture)
	if rr.Code != http.StatusCreated {
		t.Fatalf("upload = %d %s", rr.Code, rr.Body.String())
	}
	var body iconResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if again := uploadIconForTest(t, s, cookie, csrf, picture); !strings.Contains(again.Body.String(), body.Icon) {
		t.Fatalf("the same picture got another id: %s", again.Body.String())
	}
	id := strings.TrimPrefix(body.Icon, "img:")
	rr = serveAuth(s, settingsRequest(http.MethodGet, "/v1/icons/"+id, "", cookie, ""))
	if rr.Code != http.StatusOK || rr.Header().Get("Content-Type") != "image/png" || !bytes.Equal(rr.Body.Bytes(), picture) {
		t.Fatalf("get = %d %v", rr.Code, rr.Header())
	}

	for name, data := range map[string][]byte{
		"svg":   []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`),
		"html":  []byte("<html></html>"),
		"large": testPNG(t, iconMaxSide+1),
	} {
		if rr := uploadIconForTest(t, s, cookie, csrf, data); rr.Code != http.StatusUnprocessableEntity {
			t.Errorf("%s = %d, want 422", name, rr.Code)
		}
	}
	if rr := uploadIconForTest(t, s, cookie, csrf, make([]byte, iconBodyLimit+1)); rr.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("too many bytes = %d, want 413", rr.Code)
	}
	for _, bad := range []string{"nope", "..%2f..%2fconfig.toml", strings.Repeat("a", 32)} {
		if rr := serveAuth(s, settingsRequest(http.MethodGet, "/v1/icons/"+bad, "", cookie, "")); rr.Code != http.StatusNotFound {
			t.Errorf("get %q = %d, want 404", bad, rr.Code)
		}
	}
}

// Spec 100 REQ-PIN-005: an agent can wear an uploaded picture.
func TestAvatarUploadedPicture(t *testing.T) {
	s, _, cookie, csrf := newT016AgentsServer(t, avatarTestConfig)
	picture := testPNG(t, 32)
	var icon iconResponse
	if err := json.Unmarshal(uploadIconForTest(t, s, cookie, csrf, picture).Body.Bytes(), &icon); err != nil {
		t.Fatal(err)
	}
	put := func(image string) (int, []byte) {
		rr := avatarRequest(t, s, http.MethodPut, "/v1/agents/coder/avatar", map[string]any{"avatar": map[string]any{"kind": "image", "image": image}}, cookie, csrf)
		return rr.code, rr.body
	}
	code, raw := put(icon.Icon)
	if code != http.StatusOK {
		t.Fatalf("PUT = %d %s", code, raw)
	}
	var saved avatarResponse
	avatarJSON(t, raw, &saved)
	if saved.Avatar.Kind != avatar.KindImage || saved.Avatar.Image != icon.Icon || len(saved.Avatar.Sprite.Head) == 0 {
		t.Fatalf("saved avatar = %+v", saved.Avatar)
	}
	rr := serveAuth(s, settingsRequest(http.MethodGet, "/v1/agents/coder/avatar.svg", "", cookie, ""))
	if rr.Header().Get("Content-Type") != "image/png" || !bytes.Equal(rr.Body.Bytes(), picture) {
		t.Fatalf("avatar image = %v", rr.Header())
	}
	for _, bad := range []string{"", "img:x", "img:" + strings.Repeat("b", 32)} {
		if code, _ := put(bad); code != http.StatusUnprocessableEntity {
			t.Errorf("PUT %q = %d, want 422", bad, code)
		}
	}
}

// Spec 100 REQ-PIN-003: an agent is pinned and unpinned, the main one too.
func TestRoomPin(t *testing.T) {
	backend := newFakeWebBackend()
	backend.agents = []Agent{{Name: "lana", Kind: "agent"}}
	s, cookie, csrf := newLoggedInSessionServer(t, backend)
	pin := func(name, body string) *httptest.ResponseRecorder {
		return serveAuth(s, sessionTestRequest(http.MethodPost, "/v1/rooms/"+name+"/pin", body, cookie, csrf))
	}
	if rr := pin("lana", `{"pinned":true}`); rr.Code != http.StatusOK || roomRowForTest(t, s, cookie, "lana").PinnedAt <= 0 {
		t.Fatalf("pin = %d %s", rr.Code, rr.Body.String())
	}
	if rr := pin("lana", `{"pinned":false}`); rr.Code != http.StatusOK || roomRowForTest(t, s, cookie, "lana").PinnedAt != 0 {
		t.Fatalf("unpin = %d %s", rr.Code, rr.Body.String())
	}
	assertAuthError(t, pin("lana", `{"pinned":"yes"}`), http.StatusBadRequest, "invalid_body")
	assertAuthError(t, pin("missing", `{"pinned":true}`), http.StatusNotFound, "room_not_found")
}

func TestPeerRouteIcons(t *testing.T) {
	for _, c := range []struct {
		method, rel string
		want        bool
	}{
		{http.MethodPost, "icons", true},
		{http.MethodGet, "icons/abc", true},
		{http.MethodGet, "icons", false},
		{http.MethodDelete, "icons/abc", false},
		{http.MethodGet, "icons/abc/def", false},
		{http.MethodPost, "rooms/dana/pin", false},
	} {
		if got := isPeerAllowedRoute(c.method, c.rel); got != c.want {
			t.Errorf("%s %s = %v, want %v", c.method, c.rel, got, c.want)
		}
	}
}
