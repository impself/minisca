package httpapi

import (
	"archive/zip"
	"bytes"
	"encoding/json/v2"
	"errors"
	"io"
	"mime/multipart"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/impself/minisca/internal/app"
	"github.com/impself/minisca/internal/store"
	"github.com/jackc/pgx/v5"
)

func TestSkillPackageFiles(t *testing.T) {
	r, svc := newTestRouter(t)
	request := func(method, path, media string, body io.Reader, status int) []byte {
		t.Helper()
		req := httptest.NewRequest(method, path, body)
		req.Header.Set("Content-Type", media)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body.String())
		}
		return w.Body.Bytes()
	}
	upload := func(name string, content []byte) store.SkillDetail {
		t.Helper()
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		f, err := form.CreateFormFile("file", name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write(content); err != nil {
			t.Fatal(err)
		}
		if err := form.Close(); err != nil {
			t.Fatal(err)
		}
		result := request("POST", "/api/skills/import", form.FormDataContentType(), &body, 201)
		var detail store.SkillDetail
		if err := json.Unmarshal(result, &detail); err != nil {
			t.Fatal(err)
		}
		return detail
	}
	main := "---\nname: catalogue\ndescription: >-\n  Inspect\n  catalogue\n---\n# Catalogue\nRead the reference."
	skill := upload("guide.md", []byte(main))
	if skill.Title != "catalogue" || skill.Description != "Inspect catalogue" || skill.SkillMD != main {
		t.Fatalf("metadata: %+v", skill)
	}
	base := "/api/skills/" + skill.ID
	for _, body := range []string{
		`{"path":"scripts/check.py","content":"print(1)\r\n"}`,
		`{"path":"assets/icon.bin","content":"AP+A","binary":true}`,
		`{"path":"references/guide.md","content":"# Guide"}`,
	} {
		request("PUT", base+"/file", "application/json", strings.NewReader(body), 200)
	}
	request("PUT", base, "application/json", strings.NewReader(`{"skill_md":"# Updated\nInstructions"}`), 200)
	archive := request("GET", base+"/export.zip", "", nil, 200)
	z, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"SKILL.md": "# Updated\nInstructions", "assets/icon.bin": "\x00\xff\x80",
		"scripts/check.py": "print(1)\r\n", "references/guide.md": "# Guide",
	} {
		f, err := z.Open("updated/" + name)
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(f)
		f.Close()
		if err != nil || string(b) != want {
			t.Fatalf("%s: %q %v", name, b, err)
		}
	}
	copy := upload("copy.zip", archive)
	if copy.FileCount != 3 || !copy.HasScripts {
		t.Fatalf("import: %+v", copy)
	}
	data := request("GET", "/api/skills/"+copy.ID+"/file?path=assets/icon.bin", "", nil, 200)
	var asset store.SkillFile
	if err := json.Unmarshal(data, &asset); err != nil || !asset.Binary || asset.Content != "AP+A" || asset.SizeBytes != 3 {
		t.Fatalf("asset: %s", data)
	}

	ctx := t.Context()
	imported, err := svc.ImportTask(ctx, writeSourceZip(t, "main.go", "package main\n"), app.ScanInput{})
	if err != nil {
		t.Fatal(err)
	}
	selected, err := svc.Store.ReviewSkills(ctx, []string{skill.ID})
	if err != nil {
		t.Fatal(err)
	}
	run, err := svc.Store.StartReviewWithBudget(ctx, store.ReviewRunInput{TaskID: imported.Task.ID,
		SnapshotDigest: *imported.Task.SourceDigest, Model: "test", SkillVersionIDs: []int64{selected[0].VersionID}})
	if err != nil {
		t.Fatal(err)
	}
	content, err := svc.Store.ReadRunSkillFile(ctx, run, skill.ID, "scripts/check.py")
	if err != nil || content != "print(1)\r\n" {
		t.Fatalf("read: %q %v", content, err)
	}
	for _, entry := range [][2]string{{copy.ID, "scripts/check.py"}, {skill.ID, "assets/icon.bin"}} {
		if _, err := svc.Store.ReadRunSkillFile(ctx, run, entry[0], entry[1]); !errors.Is(err, pgx.ErrNoRows) {
			t.Fatalf("unexpected access: %v", err)
		}
	}
	request("DELETE", base+"/file?path=references/guide.md", "", nil, 200)
	request("GET", base+"/file?path=references/guide.md", "", nil, 404)
}
