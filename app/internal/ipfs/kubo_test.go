package ipfs

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const cid1 = "bafybeigdyrzt5sfp7udm7hu76uh7y26nf3efuylqabf3oclgtqy55fbzdi"

func TestAddParsesHash(t *testing.T) {
	var gotPath, gotQuery, gotMethod, gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod, gotPath, gotQuery = r.Method, r.URL.Path, r.URL.RawQuery
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Error(err)
		}
		f, _, err := r.FormFile("file")
		if err != nil {
			t.Error(err)
			return
		}
		b, _ := io.ReadAll(f)
		gotBody = string(b)
		io.WriteString(w, `{"Name":"x","Hash":"`+cid1+`","Size":"3"}`+"\n")
	}))
	defer srv.Close()
	got, err := Kubo{API: srv.URL}.Add([]byte("abc"))
	if err != nil {
		t.Fatal(err)
	}
	if got != cid1 {
		t.Fatalf("cid %q", got)
	}
	if gotMethod != "POST" || gotPath != "/api/v0/add" || gotBody != "abc" {
		t.Fatalf("request: %s %s body=%q", gotMethod, gotPath, gotBody)
	}
	for _, want := range []string{"cid-version=1", "pin=true"} {
		if !strings.Contains(gotQuery, want) {
			t.Errorf("query %q lacks %s", gotQuery, want)
		}
	}
}

func TestCatReturnsBody(t *testing.T) {
	var gotMethod, gotArg string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod, gotArg = r.Method, r.URL.Query().Get("arg")
		io.WriteString(w, "hello\n")
	}))
	defer srv.Close()
	b, err := Kubo{API: srv.URL}.Cat(cid1)
	if err != nil || string(b) != "hello\n" {
		t.Fatalf("%q %v", b, err)
	}
	if gotMethod != "POST" || gotArg != cid1 {
		t.Fatalf("request: %s arg=%q", gotMethod, gotArg)
	}
}

func TestAddHTTPErrorSurfaced(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"Message":"repo is locked","Code":0,"Type":"error"}`, 500)
	}))
	defer srv.Close()
	_, err := Kubo{API: srv.URL}.Add([]byte("x"))
	if err == nil || !strings.Contains(err.Error(), "500") || !strings.Contains(err.Error(), "repo is locked") {
		t.Fatalf("want status and message, got %v", err)
	}
}

func TestCatHTTPErrorSurfaced(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "nope", 500)
	}))
	defer srv.Close()
	if _, err := (Kubo{API: srv.URL}).Cat(cid1); err == nil || !strings.Contains(err.Error(), "500") {
		t.Fatalf("got %v", err)
	}
}

func TestAddRejectsBadResponses(t *testing.T) {
	for name, body := range map[string]string{
		"not json":      "<html>",
		"empty hash":    `{"Name":"x","Hash":"","Size":"3"}`,
		"hash with &":   `{"Hash":"a&b=c"}`,
		"hash too long": `{"Hash":"` + strings.Repeat("a", 300) + `"}`,
	} {
		body := body
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, body) }))
		if _, err := (Kubo{API: srv.URL}).Add([]byte("x")); err == nil {
			t.Errorf("%s: accepted", name)
		}
		srv.Close()
	}
}

func TestCatRejectsBadCIDWithoutRequest(t *testing.T) {
	hit := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hit = true }))
	defer srv.Close()
	for _, c := range []string{"", "a&b", "x y", "../etc", strings.Repeat("a", 300), "ipfs://x"} {
		if _, err := (Kubo{API: srv.URL}).Cat(c); err == nil {
			t.Errorf("cid %q accepted", c)
		}
	}
	if hit {
		t.Error("an invalid CID reached the node")
	}
}

func TestCatLimitsResponseSize(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(make([]byte, MaxObjectSize+1))
	}))
	defer srv.Close()
	if _, err := (Kubo{API: srv.URL}).Cat(cid1); err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Fatalf("got %v", err)
	}
}

func TestAddRejectsOversizedInput(t *testing.T) {
	if _, err := (Kubo{API: "http://127.0.0.1:1"}).Add(make([]byte, MaxObjectSize+1)); err == nil {
		t.Fatal("oversized input accepted")
	}
}

func TestTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(500 * time.Millisecond)
	}))
	defer srv.Close()
	start := time.Now()
	_, err := Kubo{API: srv.URL, Timeout: 50 * time.Millisecond}.Cat(cid1)
	if err == nil {
		t.Fatal("expected timeout")
	}
	if time.Since(start) > 400*time.Millisecond {
		t.Fatalf("timeout not enforced, took %v", time.Since(start))
	}
}

func TestUnreachableNodeGivesActionableError(t *testing.T) {
	_, err := Kubo{API: "http://127.0.0.1:1", Timeout: time.Second}.Cat(cid1)
	if err == nil || !strings.Contains(err.Error(), "IPFS") {
		t.Fatalf("got %v", err)
	}
}

func TestDefaultAPI(t *testing.T) {
	if DefaultAPI != "http://127.0.0.1:5001" {
		t.Fatal(DefaultAPI)
	}
	if got := (Kubo{}).base(); got != DefaultAPI {
		t.Fatal(got)
	}
	if got := (Kubo{API: "http://h:1/"}).base(); got != "http://h:1" {
		t.Fatal(got)
	}
}
