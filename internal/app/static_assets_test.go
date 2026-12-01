package app

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/jshmcz/ChargingHub/internal/config"
)

func TestStaticMobileAssets(t *testing.T) {
	tmp := t.TempDir()
	mobileDir := filepath.Join(tmp, "mobile")
	adminDir := filepath.Join(tmp, "admin")
	if err := os.MkdirAll(filepath.Join(mobileDir, "assets"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(adminDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mobileDir, "index.html"), []byte("<html>MOBILE</html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mobileDir, "assets", "app.js"), []byte("// JS"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mobileDir, "assets", "app.css"), []byte("/* CSS */"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(adminDir, "index.html"), []byte("<html>ADMIN</html>"), 0o644); err != nil {
		t.Fatal(err)
	}

	a := &App{Cfg: config.Config{StaticDir: adminDir, MobileDir: mobileDir}}
	h := a.static()

	cases := []struct {
		path       string
		wantStatus int
		wantBody   string
	}{
		{"/m/", 200, "<html>MOBILE</html>"},
		{"/m", 200, "<html>MOBILE</html>"},
		{"/m/assets/app.js", 200, "// JS"},
		{"/m/assets/app.css", 200, "/* CSS */"},
		{"/", 200, "<html>ADMIN</html>"},
	}
	for _, c := range cases {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, c.path, nil))
		if rec.Code != c.wantStatus {
			t.Errorf("%s: status %d, want %d", c.path, rec.Code, c.wantStatus)
		}
		if rec.Body.String() != c.wantBody {
			t.Errorf("%s: body %q, want %q", c.path, rec.Body.String(), c.wantBody)
		}
	}
}
