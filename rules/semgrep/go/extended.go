package sample

import (
	"context"
	"crypto/md5"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"database/sql"
	"fmt"
	"html/template"
	"io"
	"log"
	"math/rand"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
)

func testRules(w http.ResponseWriter, r *http.Request, db *sql.DB, userInput string, editToken string, expected string) {
	// ruleid: minisca.go.cwe78-exec-command-dynamic
	_ = exec.Command("sh", "-c", userInput)
	// ruleid: minisca.go.cwe78-exec-command-dynamic
	_ = exec.Command(userInput, "--version")
	// ok: minisca.go.cwe78-exec-command-dynamic
	_ = exec.Command("git", "status")

	// ruleid: minisca.go.cwe89-sql-concat
	_, _ = db.Query("SELECT * FROM users WHERE name = '" + userInput + "'")
	// ruleid: minisca.go.cwe89-sql-concat
	_, _ = db.Exec(fmt.Sprintf("DELETE FROM notes WHERE id = %s", userInput))
	// ok: minisca.go.cwe89-sql-concat
	_, _ = db.Query("SELECT * FROM users WHERE name = $1", userInput)

	// ruleid: minisca.go.cwe22-filepath-join-read, minisca.go.cwe22-os-open-dynamic
	_, _ = os.ReadFile(filepath.Join("/srv/data", userInput))
	// ok: minisca.go.cwe22-os-open-dynamic
	_, _ = os.ReadFile("config.example.json")

	// ruleid: minisca.go.cwe918-http-client-dynamic
	_, _ = http.Get(userInput)
	// ruleid: minisca.go.cwe918-http-client-dynamic
	_, _ = http.NewRequestWithContext(context.Background(), "GET", userInput, nil)
	// ok: minisca.go.cwe918-http-client-dynamic
	_, _ = http.Get("https://example.com/health")

	// ruleid: minisca.go.cwe79-template-html-type
	_ = template.HTML(userInput)
	// ok: minisca.go.cwe79-template-html-type
	_ = template.HTML("<b>ok</b>")

	// ruleid: minisca.go.cwe79-http-write-dynamic
	_, _ = fmt.Fprintf(w, "hello %s", userInput)
	// ok: minisca.go.cwe79-http-write-dynamic
	_, _ = io.WriteString(w, "ok")

	// ruleid: minisca.go.cwe295-tls-insecure-skip-verify
	_ = &tls.Config{InsecureSkipVerify: true}
	// ok: minisca.go.cwe295-tls-insecure-skip-verify
	_ = &tls.Config{MinVersion: tls.VersionTLS12}

	// ruleid: minisca.go.cwe327-weak-hash
	_ = md5.New()
	// ok: minisca.go.cwe327-weak-hash
	_ = sha256.New()

	// ruleid: minisca.go.cwe338-math-rand
	_ = rand.Intn(100)

	// ruleid: minisca.go.cwe732-permissive-file-mode
	_ = os.WriteFile("out.txt", []byte("a"), 0777)
	// ok: minisca.go.cwe732-permissive-file-mode
	_ = os.WriteFile("out.txt", []byte("a"), 0600)

	// ruleid: minisca.go.cwe601-http-redirect-dynamic
	http.Redirect(w, r, userInput, http.StatusFound)
	// ok: minisca.go.cwe601-http-redirect-dynamic
	http.Redirect(w, r, "/home", http.StatusFound)

	// ruleid: minisca.go.cwe798-hardcoded-secret
	const apiSecret = "super-secret-value"
	// ok: minisca.go.cwe798-hardcoded-secret
	const appName = "dropnote"
	_ = apiSecret
	_ = appName

	// ruleid: minisca.go.cwe532-log-request-info
	log.Printf("req=%v", r.Header)
	// ok: minisca.go.cwe532-log-request-info
	log.Printf("path=%s", r.URL.Path)

	// ruleid: minisca.go.cwe208-plain-secret-compare
	if editToken == expected {
		_ = editToken
	}
	// ok: minisca.go.cwe208-plain-secret-compare
	if editToken != "" && subtle.ConstantTimeCompare([]byte(editToken), []byte(expected)) == 1 {
		_ = editToken
	}
}
