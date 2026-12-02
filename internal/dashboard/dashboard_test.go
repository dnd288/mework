package dashboard

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"
)

var (
	tokenDecl    = regexp.MustCompile(`(?m)^\s*(--mz-[a-z0-9_-]+):\s*([^;]+);`)
	assetRefAttr = regexp.MustCompile(`(?:href|src)="(/assets/[^"]+)"`)
)

func TestDistIncludesDesignSystemTokens(t *testing.T) {
	src, err := os.ReadFile("../../design-system/tokens.css")
	if err != nil {
		t.Fatalf("read tokens.css: %v", err)
	}
	var tokenNames []string
	for _, m := range tokenDecl.FindAllStringSubmatch(string(src), -1) {
		tokenNames = append(tokenNames, m[1])
	}
	if len(tokenNames) == 0 {
		t.Fatal("no --mz-* tokens found in design-system/tokens.css")
	}

	var cssBundle strings.Builder
	err = fs.WalkDir(distFS, "dist/assets", func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() || !strings.HasSuffix(p, ".css") {
			return walkErr
		}
		b, readErr := distFS.ReadFile(p)
		if readErr != nil {
			return readErr
		}
		cssBundle.Write(b)
		cssBundle.WriteByte('\n')
		return nil
	})
	if err != nil {
		t.Fatalf("walk dist/assets: %v", err)
	}
	builtCSS := cssBundle.String()
	if builtCSS == "" {
		t.Fatal("no built .css files found in dist/assets")
	}
	for _, name := range tokenNames {
		if !strings.Contains(builtCSS, name) {
			t.Errorf("%s from design-system/tokens.css missing in built dist/assets CSS (run pnpm --dir web build)", name)
		}
	}
}

func TestServeIndexAndAssets(t *testing.T) {
	mux := http.NewServeMux()
	RegisterRoutes(mux)

	for _, route := range []string{"/", "/dashboard"} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, route, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s status = %d", route, rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
			t.Fatalf("%s content-type = %q", route, ct)
		}
		body := rec.Body.String()
		if !strings.Contains(body, `<div id="root"></div>`) {
			t.Fatalf("%s HTML missing #root mount point", route)
		}
	}

	indexBytes, err := distFS.ReadFile("dist/index.html")
	if err != nil {
		t.Fatalf("read embedded dist/index.html: %v", err)
	}
	assets := assetRefAttr.FindAllStringSubmatch(string(indexBytes), -1)
	if len(assets) == 0 {
		t.Fatal("no /assets/ links found in dist/index.html")
	}
	hasJS := false
	hasCSS := false
	for _, m := range assets {
		assetPath := m[1]
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, assetPath, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("asset %s status = %d", assetPath, rec.Code)
		}
		ct := rec.Header().Get("Content-Type")
		if strings.HasSuffix(assetPath, ".css") {
			hasCSS = true
			if !strings.Contains(ct, "text/css") {
				t.Fatalf("asset %s content-type = %q, want text/css", assetPath, ct)
			}
			if !strings.Contains(rec.Body.String(), "--mz-bg-app") {
				t.Fatalf("served CSS %s missing --mz-bg-app", assetPath)
			}
		}
		if strings.HasSuffix(assetPath, ".js") {
			hasJS = true
			if !strings.Contains(ct, "javascript") {
				t.Fatalf("asset %s content-type = %q, want javascript", assetPath, ct)
			}
		}
	}
	if !hasJS || !hasCSS {
		t.Fatalf("expected both JS and CSS assets in dist/index.html, got js=%v css=%v", hasJS, hasCSS)
	}
}
