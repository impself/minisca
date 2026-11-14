package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func newTestServer(t *testing.T) *Server {
	t.Helper()
	return NewServer(t.TempDir())
}

func TestCreateAndRead(t *testing.T) {
	srv := newTestServer(t)

	create := httptest.NewRequest(http.MethodPost, "/notes", strings.NewReader("hello dropnote"))
	createW := httptest.NewRecorder()
	srv.ServeHTTP(createW, create)
	if createW.Code != http.StatusCreated {
		t.Fatalf("create status = %d, body = %s", createW.Code, createW.Body.String())
	}
	var created struct {
		ID    string `json:"id"`
		Token string `json:"token"`
	}
	if err := json.Unmarshal(createW.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}

	read := httptest.NewRequest(http.MethodGet, "/notes/"+created.ID, nil)
	readW := httptest.NewRecorder()
	srv.ServeHTTP(readW, read)
	if readW.Code != http.StatusOK || !strings.Contains(readW.Body.String(), "hello dropnote") {
		t.Fatalf("read status = %d, body = %s", readW.Code, readW.Body.String())
	}
}

func TestUpdateRequiresToken(t *testing.T) {
	srv := newTestServer(t)

	create := httptest.NewRequest(http.MethodPost, "/notes", strings.NewReader("v1"))
	createW := httptest.NewRecorder()
	srv.ServeHTTP(createW, create)
	var created struct {
		ID    string `json:"id"`
		Token string `json:"token"`
	}
	if err := json.Unmarshal(createW.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}

	noToken := httptest.NewRequest(http.MethodPost, "/notes/"+created.ID, strings.NewReader("v2"))
	noToken.Header.Del("X-Edit-Token")
	noTokenW := httptest.NewRecorder()
	srv.ServeHTTP(noTokenW, noToken)
	if noTokenW.Code != http.StatusForbidden {
		t.Fatalf("update without token status = %d", noTokenW.Code)
	}

	withToken := httptest.NewRequest(http.MethodPost, "/notes/"+created.ID, strings.NewReader("v2"))
	withToken.Header.Set("X-Edit-Token", created.Token)
	withTokenW := httptest.NewRecorder()
	srv.ServeHTTP(withTokenW, withToken)
	if withTokenW.Code != http.StatusNoContent {
		t.Fatalf("update with token status = %d", withTokenW.Code)
	}

	read := httptest.NewRequest(http.MethodGet, "/notes/"+created.ID, nil)
	readW := httptest.NewRecorder()
	srv.ServeHTTP(readW, read)
	if !strings.Contains(readW.Body.String(), "v2") {
		t.Fatalf("updated content not visible: %s", readW.Body.String())
	}
}
