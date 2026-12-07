package api

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/SkylerGodfrey/magicmirror-agent/internal/gymphotos"
	"github.com/SkylerGodfrey/magicmirror-agent/internal/photos"
	"github.com/gin-gonic/gin"
)

// gymTestServer has no mmManager: if any gymnastics handler tried to
// restart MagicMirror, the nil manager would panic and fail the test.
func gymTestServer(t *testing.T) (*Server, string) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	dir := t.TempDir()
	photosDir := filepath.Join(dir, "photos")
	if err := os.MkdirAll(photosDir, 0o755); err != nil {
		t.Fatal(err)
	}
	s := &Server{
		router:        gin.New(),
		gymPhotoStore: photos.NewStore(photosDir),
		gymManifest:   gymphotos.NewStore(filepath.Join(dir, "manifest.json")),
	}
	s.registerGymPhotoRoutes(s.router.Group("/portal/api"))
	return s, dir
}

func halfTransparentPNG(t *testing.T) []byte {
	img := image.NewNRGBA(image.Rect(0, 0, 40, 80))
	for y := 0; y < 80; y++ {
		for x := 0; x < 40; x++ {
			a := uint8(255)
			if x < 20 {
				a = 0
			}
			img.SetNRGBA(x, y, color.NRGBA{200, 0, 0, a})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func uploadReq(t *testing.T, data []byte, name, kind string) *http.Request {
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	fw, _ := w.CreateFormFile("photo", "upload.png")
	fw.Write(data)
	w.WriteField("name", name)
	w.WriteField("role", "Senior")
	w.WriteField("kind", kind)
	w.Close()
	req := httptest.NewRequest(http.MethodPost, "/portal/api/gym/photos", &body)
	req.Header.Set("Content-Type", w.FormDataContentType())
	return req
}

func gymDo(s *Server, req *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	s.router.ServeHTTP(rec, req)
	return rec
}

func gymJSONReq(method, path string, v any) *http.Request {
	b, _ := json.Marshal(v)
	req := httptest.NewRequest(method, path, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	return req
}

func TestGymUploadKeepsTransparencyAndWritesManifest(t *testing.T) {
	s, dir := gymTestServer(t)
	rec := gymDo(s, uploadReq(t, halfTransparentPNG(t), "Ava López", "athlete"))
	if rec.Code != http.StatusCreated {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	var resp struct {
		Entry    gymphotos.Entry `json:"entry"`
		Warnings []string        `json:"warnings"`
	}
	json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp.Entry.File != "ava-l-pez.png" || len(resp.Warnings) != 0 || resp.Entry.Order != 1 {
		t.Fatalf("unexpected response %+v", resp)
	}

	// Guards against photos.Store ever re-encoding (e.g. to JPEG).
	f, err := os.Open(filepath.Join(dir, "photos", resp.Entry.File))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	img, err := png.Decode(f)
	if err != nil {
		t.Fatalf("stored file is not a PNG: %v", err)
	}
	if _, _, _, a := img.At(2, 2).RGBA(); a != 0 {
		t.Fatalf("transparency lost, alpha %d", a)
	}

	m, _ := s.gymManifest.Load()
	if len(m.Items) != 1 || m.Items[0].Name != "Ava López" || !m.Items[0].Enabled {
		t.Fatalf("manifest %+v", m)
	}
}

func TestGymUploadRejectsJPEG(t *testing.T) {
	s, _ := gymTestServer(t)
	var buf bytes.Buffer
	jpeg.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 8, 8)), nil)
	if rec := gymDo(s, uploadReq(t, buf.Bytes(), "X", "athlete")); rec.Code != http.StatusBadRequest {
		t.Fatalf("status %d", rec.Code)
	}
}

func TestGymUploadNeedsNameAndValidKind(t *testing.T) {
	s, _ := gymTestServer(t)
	if rec := gymDo(s, uploadReq(t, halfTransparentPNG(t), "", "athlete")); rec.Code != http.StatusBadRequest {
		t.Fatalf("missing name: status %d", rec.Code)
	}
	if rec := gymDo(s, uploadReq(t, halfTransparentPNG(t), "X", "fan")); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad kind: status %d", rec.Code)
	}
}

func TestGymUpdateOrderDeleteAndServe(t *testing.T) {
	s, dir := gymTestServer(t)
	gymDo(s, uploadReq(t, halfTransparentPNG(t), "A One", "athlete"))
	gymDo(s, uploadReq(t, halfTransparentPNG(t), "B Two", "coach"))

	rec := gymDo(s, gymJSONReq(http.MethodPut, "/portal/api/gym/photos/a-one.png", map[string]any{"role": "Junior", "enabled": false, "gid": 123}))
	if rec.Code != http.StatusOK {
		t.Fatalf("update %d: %s", rec.Code, rec.Body)
	}
	m, _ := s.gymManifest.Load()
	if e := m.Items[m.Find("a-one.png")]; e.Role != "Junior" || e.Enabled || e.GID == nil || *e.GID != 123 {
		t.Fatalf("update not applied: %+v", e)
	}
	if rec := gymDo(s, gymJSONReq(http.MethodPut, "/portal/api/gym/photos/nope.png", map[string]any{"role": "x"})); rec.Code != http.StatusNotFound {
		t.Fatalf("update missing: %d", rec.Code)
	}

	rec = gymDo(s, gymJSONReq(http.MethodPut, "/portal/api/gym/photos-order", map[string]any{"files": []string{"b-two.png", "a-one.png"}}))
	if rec.Code != http.StatusOK {
		t.Fatalf("order %d: %s", rec.Code, rec.Body)
	}
	m, _ = s.gymManifest.Load()
	if m.Items[0].File != "b-two.png" {
		t.Fatalf("order not applied: %+v", m.Items)
	}
	if rec := gymDo(s, gymJSONReq(http.MethodPut, "/portal/api/gym/photos-order", map[string]any{"files": []string{"b-two.png"}})); rec.Code != http.StatusBadRequest {
		t.Fatalf("short order list: %d", rec.Code)
	}

	if rec := gymDo(s, httptest.NewRequest(http.MethodGet, "/portal/gym/photos/b-two.png", nil)); rec.Code != http.StatusOK {
		t.Fatalf("serve %d", rec.Code)
	}
	if rec := gymDo(s, httptest.NewRequest(http.MethodDelete, "/portal/api/gym/photos/b-two.png", nil)); rec.Code != http.StatusNoContent {
		t.Fatalf("delete %d", rec.Code)
	}
	if _, err := os.Stat(filepath.Join(dir, "photos", "b-two.png")); !os.IsNotExist(err) {
		t.Fatal("file should be gone")
	}
	if rec := gymDo(s, httptest.NewRequest(http.MethodDelete, "/portal/api/gym/photos/b-two.png", nil)); rec.Code != http.StatusNotFound {
		t.Fatalf("second delete %d", rec.Code)
	}
	if rec := gymDo(s, httptest.NewRequest(http.MethodGet, "/portal/api/gym/photos", nil)); rec.Code != http.StatusOK {
		t.Fatalf("list %d", rec.Code)
	}
}

func TestGymSameNameGetsSuffix(t *testing.T) {
	s, _ := gymTestServer(t)
	gymDo(s, uploadReq(t, halfTransparentPNG(t), "Same Name", "athlete"))
	rec := gymDo(s, uploadReq(t, halfTransparentPNG(t), "Same Name", "athlete"))
	if rec.Code != http.StatusCreated {
		t.Fatalf("status %d", rec.Code)
	}
	m, _ := s.gymManifest.Load()
	if len(m.Items) != 2 || m.Items[1].File != "same-name-1.png" {
		t.Fatalf("got %+v", m.Items)
	}
}
