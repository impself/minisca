package tools

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/impself/minisca/internal/workspace"
)

func buildSnapshotFixture(t testing.TB, files map[string]string) (string, []workspace.FileEntry, string) {
	t.Helper()
	dir := t.TempDir()
	entries := make([]workspace.FileEntry, 0, len(files))
	hAll := sha256.New()
	paths := make([]string, 0, len(files))
	for p := range files {
		paths = append(paths, p)
	}
	// 保持字典序清单
	for i := range len(paths) {
		for j := i + 1; j < len(paths); j++ {
			if paths[j] < paths[i] {
				paths[i], paths[j] = paths[j], paths[i]
			}
		}
	}
	for _, rel := range paths {
		content := files[rel]
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256([]byte(content))
		digest := hex.EncodeToString(sum[:])
		entries = append(entries, workspace.FileEntry{
			Path:   rel,
			Bytes:  int64(len(content)),
			SHA256: digest,
		})
		hAll.Write([]byte(rel + ":" + digest + "\n"))
	}
	return dir, entries, hex.EncodeToString(hAll.Sum(nil))
}

func openFixtureService(t testing.TB, dir string, entries []workspace.FileEntry, scope Scope, cache *SharedCache, digest string) *Service {
	t.Helper()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	svc, err := NewService(root, entries, scope, "")
	if err != nil {
		t.Fatal(err)
	}
	if cache != nil {
		svc.WithSharedCache(cache, digest)
	}
	return svc
}

func TestSharedCacheScopeIsolationAndZeroLeak(t *testing.T) {
	files := map[string]string{
		"public/handler.go": `package pub
import "net/http"
func RunQuery(x string) { helper(x) }
func helper(x string) {}
func Register(mux *http.ServeMux) {
	mux.HandleFunc("/public", func(w http.ResponseWriter, r *http.Request) { RunQuery(r.URL.Path) })
}
`,
		"secret/admin.go": `package secret
import "net/http"
func RunQuery(x string) { secretSink(x) }
func secretSink(x string) {}
func RegisterSecret(mux *http.ServeMux) {
	mux.HandleFunc("/admin/secret", func(w http.ResponseWriter, r *http.Request) { RunQuery(r.URL.Path) })
}
`,
	}
	dir, entries, digest := buildSnapshotFixture(t, files)
	cache := NewSharedCache(SharedCacheConfig{})

	// 1. 先以无禁读服务预热共享缓存（文件、符号倒排索引、攻击面）
	openSvc := openFixtureService(t, dir, entries, Scope{}, cache, digest)
	if _, err := openSvc.Read("secret/admin.go", 1, 5); err != nil {
		t.Fatalf("open read secret failed: %v", err)
	}
	openSym, err := openSvc.Symbols(SymbolsQuery{Symbol: "RunQuery", Mode: "definitions"})
	if err != nil {
		t.Fatalf("open symbols failed: %v", err)
	}
	if len(openSym.Items) != 2 || !openSym.Ambiguous {
		t.Fatalf("open symbols should see both RunQuery defs and mark Ambiguous, got %+v", openSym)
	}
	openSurf, err := openSvc.AttackSurface(t.Context(), AttackSurfaceQuery{})
	if err != nil {
		t.Fatalf("open surface failed: %v", err)
	}
	if len(openSurf.Entrypoints) != 2 {
		t.Fatalf("open surface should see 2 routes, got %+v", openSurf.Entrypoints)
	}

	// 2. 换用禁读 secret/ 的服务共享同一 SharedCache：绝不能泄漏任何受限路径内容或歧义计数
	restrictedSvc := openFixtureService(t, dir, entries, Scope{DenyRead: []string{"secret/"}}, cache, digest)
	if _, err := restrictedSvc.Read("secret/admin.go", 1, 5); !errors.Is(err, ErrReadDenied) {
		t.Fatalf("restricted read must deny secret/admin.go, got %v", err)
	}
	if _, err := restrictedSvc.Symbols(SymbolsQuery{Path: "secret/admin.go", Symbol: "RunQuery", Mode: "definitions"}); !errors.Is(err, ErrReadDenied) {
		t.Fatalf("restricted exact path symbols must return ErrReadDenied, got %v", err)
	}
	resSym, err := restrictedSvc.Symbols(SymbolsQuery{Symbol: "RunQuery", Mode: "definitions"})
	if err != nil {
		t.Fatalf("restricted symbols failed: %v", err)
	}
	if len(resSym.Items) != 1 || resSym.Items[0].Path != "public/handler.go" || resSym.Ambiguous || resSym.SkippedDenied != 1 {
		t.Fatalf("restricted symbols leaked secret or wrong counts: %+v", resSym)
	}
	resSecretSym, err := restrictedSvc.Symbols(SymbolsQuery{Symbol: "secretSink", Mode: "all"})
	if err != nil {
		t.Fatalf("restricted secretSink lookup failed: %v", err)
	}
	if len(resSecretSym.Items) != 0 {
		t.Fatalf("restricted symbols leaked secretSink: %+v", resSecretSym.Items)
	}
	resSurf, err := restrictedSvc.AttackSurface(t.Context(), AttackSurfaceQuery{})
	if err != nil {
		t.Fatalf("restricted surface failed: %v", err)
	}
	if len(resSurf.Entrypoints) != 1 || resSurf.Entrypoints[0].Path != "public/handler.go" || resSurf.SkippedDenied != 1 {
		t.Fatalf("restricted surface leaked secret route: %+v", resSurf)
	}
	for _, ep := range resSurf.Entrypoints {
		if strings.Contains(ep.Route, "secret") || strings.Contains(ep.Path, "secret") {
			t.Fatalf("restricted surface leaked secret entry: %+v", ep)
		}
	}
}

func TestSharedCacheConcurrentRaceAndBaselineEquivalence(t *testing.T) {
	files := make(map[string]string)
	for i := range 24 {
		files[fmt.Sprintf("pkg/svc_%02d.go", i)] = fmt.Sprintf(`package pkg
import "net/http"
func Handle_%02d(w http.ResponseWriter, r *http.Request) {
	sharedSink(r.URL.Query().Get("q"))
}
func Register_%02d(mux *http.ServeMux) {
	mux.HandleFunc("/api/v1/item_%02d", Handle_%02d)
}
`, i, i, i, i)
	}
	files["pkg/sink.go"] = "package pkg\nfunc sharedSink(s string) { _ = s }\n"

	dir, entries, digest := buildSnapshotFixture(t, files)
	baseline := openFixtureService(t, dir, entries, Scope{}, nil, "")
	wantDefs, err := baseline.Symbols(SymbolsQuery{Symbol: "sharedSink", Mode: "definitions"})
	if err != nil {
		t.Fatal(err)
	}
	wantCallers, err := baseline.Symbols(SymbolsQuery{Symbol: "sharedSink", Mode: "callers"})
	if err != nil {
		t.Fatal(err)
	}
	wantCallees, err := baseline.Symbols(SymbolsQuery{Path: "pkg/svc_05.go", Symbol: "Handle_05", Mode: "callees"})
	if err != nil {
		t.Fatal(err)
	}
	wantSurf, err := baseline.AttackSurface(t.Context(), AttackSurfaceQuery{})
	if err != nil {
		t.Fatal(err)
	}

	cache := NewSharedCache(SharedCacheConfig{})
	var wg sync.WaitGroup
	errs := make(chan error, 64)
	for g := range 16 {
		wg.Go(func() {
			svc := openFixtureService(t, dir, entries, Scope{}, cache, digest)
			if _, err := svc.Read(fmt.Sprintf("pkg/svc_%02d.go", g%24), 1, 8); err != nil {
				errs <- err
				return
			}
			gotDefs, err := svc.Symbols(SymbolsQuery{Symbol: "sharedSink", Mode: "definitions"})
			if err != nil || !reflect.DeepEqual(gotDefs, wantDefs) {
				errs <- fmt.Errorf("defs mismatch: err=%v got=%+v want=%+v", err, gotDefs, wantDefs)
				return
			}
			gotCallers, err := svc.Symbols(SymbolsQuery{Symbol: "sharedSink", Mode: "callers"})
			if err != nil || !reflect.DeepEqual(gotCallers, wantCallers) {
				errs <- fmt.Errorf("callers mismatch: err=%v got=%+v want=%+v", err, gotCallers, wantCallers)
				return
			}
			gotCallees, err := svc.Symbols(SymbolsQuery{Path: "pkg/svc_05.go", Symbol: "Handle_05", Mode: "callees"})
			if err != nil || !reflect.DeepEqual(gotCallees, wantCallees) {
				errs <- fmt.Errorf("callees mismatch: err=%v got=%+v want=%+v", err, gotCallees, wantCallees)
				return
			}
			gotSurf, err := svc.AttackSurface(t.Context(), AttackSurfaceQuery{})
			if err != nil || !reflect.DeepEqual(gotSurf, wantSurf) {
				errs <- fmt.Errorf("surface mismatch: err=%v got=%+v want=%+v", err, gotSurf, wantSurf)
				return
			}
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
}

func TestSharedCacheBoundedFileEviction(t *testing.T) {
	files := make(map[string]string)
	payload := strings.Repeat("line of code\n", 100) // ~1.3KB per file
	for i := range 20 {
		files[fmt.Sprintf("f_%02d.go", i)] = "package p\n// " + payload
	}
	dir, entries, digest := buildSnapshotFixture(t, files)
	// 将文件缓存字节上限设小，确保会触发淘汰而不会无限增长。
	cache := NewSharedCache(SharedCacheConfig{MaxFileBytes: 8 * 1024})
	svc := openFixtureService(t, dir, entries, Scope{}, cache, digest)
	for i := range 20 {
		if _, err := svc.Read(fmt.Sprintf("f_%02d.go", i), 1, 5); err != nil {
			t.Fatal(err)
		}
	}
	cache.files.mu.Lock()
	curBytes := cache.files.curBytes
	count := cache.files.ll.Len()
	cache.files.mu.Unlock()
	if curBytes > 8*1024 {
		t.Fatalf("file cache exceeded byte bound: %d > 8192", curBytes)
	}
	if count >= 20 {
		t.Fatalf("expected LRU eviction to cap entry count < 20, got %d", count)
	}
}

func TestFilterSemgrepResultEnforcesScopeAndLimit(t *testing.T) {
	dir, entries, digest := buildSnapshotFixture(t, map[string]string{
		"a.go":      "package p\n",
		"secret.go": "package p\n",
	})
	svc := openFixtureService(t, dir, entries, Scope{DenyRead: []string{"secret.go"}}, NewSharedCache(SharedCacheConfig{}), digest)
	raw := SemgrepResult{
		Status: "ok",
		Findings: []SemgrepFinding{
			{RuleID: "r1", Path: "secret.go", Start: 1, End: 1},
			{RuleID: "r2", Path: "a.go", Start: 1, End: 1},
			{RuleID: "r3", Path: "a.go", Start: 2, End: 2},
		},
	}
	got := svc.filterSemgrepResult(raw, 1)
	if len(got.Findings) != 1 || got.Findings[0].RuleID != "r2" || !got.Truncated {
		t.Fatalf("filterSemgrepResult failed scope/limit enforcement: %+v", got)
	}
}

func TestSharedCacheEmptyDigestStaysUncached(t *testing.T) {
	dir, entries, _ := buildSnapshotFixture(t, map[string]string{
		"a.go": "package p\nfunc Foo() {}\n",
	})
	cache := NewSharedCache(SharedCacheConfig{})
	// snapshotDigest 为空时必须遵守 WithSharedCache 契约：不写入也不命中 SharedCache。
	svc := openFixtureService(t, dir, entries, Scope{}, cache, "")
	if _, err := svc.Symbols(SymbolsQuery{Symbol: "Foo", Mode: "definitions"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AttackSurface(t.Context(), AttackSurfaceQuery{}); err != nil {
		t.Fatal(err)
	}
	cache.fileSymbols.mu.Lock()
	symCount := cache.fileSymbols.ll.Len()
	cache.fileSymbols.mu.Unlock()
	cache.fileSurface.mu.Lock()
	surfCount := cache.fileSurface.ll.Len()
	cache.fileSurface.mu.Unlock()
	if symCount != 0 || surfCount != 0 {
		t.Fatalf("empty snapshotDigest must not populate SharedCache: sym=%d surf=%d", symCount, surfCount)
	}
}

func TestSharedCacheFlightGroupCancelIsolation(t *testing.T) {
	var fg flightGroup[string]
	started := make(chan struct{})
	release := make(chan struct{})
	var runs atomic.Int32

	ctxA, cancelA := context.WithCancel(t.Context())
	defer cancelA()
	errA := make(chan error, 1)
	go func() {
		_, err := fg.DoContext(ctxA, "shared-key", func() (string, error) {
			runs.Add(1)
			close(started)
			<-release
			return "ok-value", nil
		})
		errA <- err
	}()
	<-started

	// B 加入同一 singleflight；随后取消 A，B 仍应正常拿到后台加载结果，且 A 立即收到 context.Canceled。
	resB := make(chan string, 1)
	errB := make(chan error, 1)
	go func() {
		v, err := fg.DoContext(t.Context(), "shared-key", func() (string, error) {
			runs.Add(1)
			return "should-not-run", nil
		})
		resB <- v
		errB <- err
	}()
	time.Sleep(20 * time.Millisecond)

	cancelA()
	select {
	case err := <-errA:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("caller A expected context.Canceled, got %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("caller A did not return promptly on cancel")
	}

	close(release)
	select {
	case err := <-errB:
		if err != nil {
			t.Fatalf("caller B must not be failed by caller A cancellation: %v", err)
		}
		if got := <-resB; got != "ok-value" {
			t.Fatalf("caller B got %q, want ok-value", got)
		}
	case <-time.After(time.Second):
		t.Fatal("caller B timed out waiting for shared load")
	}
	if runs.Load() != 1 {
		t.Fatalf("expected singleflight loader to run exactly once, ran %d", runs.Load())
	}
}

func TestSharedCacheSymbolsImplementationsEquivalence(t *testing.T) {
	files := map[string]string{
		"java/AuthProvider.java": `package demo;
public interface AuthProvider { boolean check(String tok); }
`,
		"java/PublicAuth.java": `package demo;
public class PublicAuth implements AuthProvider {
	public boolean check(String tok) { return tok != null; }
}
`,
		"secret/AdminAuth.java": `package demo;
public class AdminAuth implements AuthProvider {
	public boolean check(String tok) { return true; }
}
`,
	}
	dir, entries, digest := buildSnapshotFixture(t, files)
	cache := NewSharedCache(SharedCacheConfig{})

	// 预热无禁读索引
	openSvc := openFixtureService(t, dir, entries, Scope{}, cache, digest)
	openRes, err := openSvc.Symbols(SymbolsQuery{Symbol: "AuthProvider", Mode: "implementations"})
	if err != nil {
		t.Fatal(err)
	}
	if len(openRes.Items) != 2 {
		t.Fatalf("expected 2 implementations in open scope, got %+v", openRes.Items)
	}
	// 修改返回结果的 SuperTypes 不得污染缓存
	if len(openRes.Items[0].SuperTypes) > 0 {
		openRes.Items[0].SuperTypes[0] = "MUTATED"
	}
	againRes, err := openSvc.Symbols(SymbolsQuery{Symbol: "AuthProvider", Mode: "implementations"})
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range againRes.Items {
		for _, st := range it.SuperTypes {
			if st == "MUTATED" {
				t.Fatalf("mutating caller result corrupted SharedCache: %+v", it)
			}
		}
	}

	// 禁读 secret/ + 目录前缀过滤：必须与无缓存基线逐字段一致
	scope := Scope{DenyRead: []string{"secret/"}}
	baseSvc := openFixtureService(t, dir, entries, scope, nil, "")
	cachedSvc := openFixtureService(t, dir, entries, scope, cache, digest)
	for _, q := range []SymbolsQuery{
		{Symbol: "AuthProvider", Mode: "implementations"},
		{Path: "java", Symbol: "AuthProvider", Mode: "implementations"},
		{Path: "java/", Symbol: "AuthProvider", Mode: "implementations"},
	} {
		want, err := baseSvc.Symbols(q)
		if err != nil {
			t.Fatal(err)
		}
		got, err := cachedSvc.Symbols(q)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("query %+v mismatch:\ngot =%+v\nwant=%+v", q, got, want)
		}
	}
}

func makeBenchSnapshot(b *testing.B, fileCount int) (string, []workspace.FileEntry, string) {
	b.Helper()
	files := make(map[string]string, fileCount+1)
	for i := range fileCount {
		files[fmt.Sprintf("pkg/handler_%03d.go", i)] = fmt.Sprintf(`package pkg
import "net/http"
func Handler_%03d(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query().Get("id")
	execQuery(q)
}
func Register_%03d(mux *http.ServeMux) {
	mux.HandleFunc("/api/items/%03d/{id}", Handler_%03d)
}
`, i, i, i, i)
	}
	files["pkg/db.go"] = "package pkg\nfunc execQuery(sql string) { _ = sql }\n"
	return buildSnapshotFixture(b, files)
}

func BenchmarkSymbolsColdVsSharedCache(b *testing.B) {
	dir, entries, digest := makeBenchSnapshot(b, 60)

	b.Run("Cold_NoSharedCache", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			root, err := os.OpenRoot(dir)
			if err != nil {
				b.Fatal(err)
			}
			svc, err := NewService(root, entries, Scope{}, "")
			if err != nil {
				_ = root.Close()
				b.Fatal(err)
			}
			res, err := svc.Symbols(SymbolsQuery{Symbol: "execQuery", Mode: "callers", Limit: 50})
			_ = svc.Close()
			if err != nil || len(res.Items) == 0 {
				b.Fatalf("unexpected result: len=%d err=%v", len(res.Items), err)
			}
		}
	})

	b.Run("Warm_SharedCacheIndex", func(b *testing.B) {
		cache := NewSharedCache(SharedCacheConfig{})
		// 预热共享缓存（模拟同快照多个并发 Worker / Verifier 复用）
		warmSvc := openFixtureService(b, dir, entries, Scope{}, cache, digest)
		if _, err := warmSvc.Symbols(SymbolsQuery{Symbol: "execQuery", Mode: "callers", Limit: 50}); err != nil {
			b.Fatal(err)
		}
		b.ReportAllocs()
		for b.Loop() {
			root, err := os.OpenRoot(dir)
			if err != nil {
				b.Fatal(err)
			}
			svc, err := NewService(root, entries, Scope{}, "")
			if err != nil {
				_ = root.Close()
				b.Fatal(err)
			}
			svc.WithSharedCache(cache, digest)
			res, err := svc.Symbols(SymbolsQuery{Symbol: "execQuery", Mode: "callers", Limit: 50})
			_ = svc.Close()
			if err != nil || len(res.Items) == 0 {
				b.Fatalf("unexpected result: len=%d err=%v", len(res.Items), err)
			}
		}
	})
}

func BenchmarkAttackSurfaceColdVsSharedCache(b *testing.B) {
	dir, entries, digest := makeBenchSnapshot(b, 60)
	ctx := b.Context()

	b.Run("Cold_NoSharedCache", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			root, err := os.OpenRoot(dir)
			if err != nil {
				b.Fatal(err)
			}
			svc, err := NewService(root, entries, Scope{}, "")
			if err != nil {
				_ = root.Close()
				b.Fatal(err)
			}
			res, err := svc.AttackSurface(ctx, AttackSurfaceQuery{})
			_ = svc.Close()
			if err != nil || len(res.Entrypoints) == 0 {
				b.Fatalf("unexpected surface: len=%d err=%v", len(res.Entrypoints), err)
			}
		}
	})

	b.Run("Warm_SharedCache", func(b *testing.B) {
		cache := NewSharedCache(SharedCacheConfig{})
		warmSvc := openFixtureService(b, dir, entries, Scope{}, cache, digest)
		if _, err := warmSvc.AttackSurface(ctx, AttackSurfaceQuery{}); err != nil {
			b.Fatal(err)
		}
		b.ReportAllocs()
		for b.Loop() {
			root, err := os.OpenRoot(dir)
			if err != nil {
				b.Fatal(err)
			}
			svc, err := NewService(root, entries, Scope{}, "")
			if err != nil {
				_ = root.Close()
				b.Fatal(err)
			}
			svc.WithSharedCache(cache, digest)
			res, err := svc.AttackSurface(ctx, AttackSurfaceQuery{})
			_ = svc.Close()
			if err != nil || len(res.Entrypoints) == 0 {
				b.Fatalf("unexpected surface: len=%d err=%v", len(res.Entrypoints), err)
			}
		}
	})
}

func BenchmarkReadColdVsSharedCache(b *testing.B) {
	dir, entries, digest := makeBenchSnapshot(b, 20)

	b.Run("Cold_NoSharedCache", func(b *testing.B) {
		svc := openFixtureService(b, dir, entries, Scope{}, nil, "")
		b.ReportAllocs()
		for b.Loop() {
			if _, err := svc.Read("pkg/handler_000.go", 1, 10); err != nil {
				b.Fatal(err)
			}
		}
	})

	b.Run("Warm_SharedCache", func(b *testing.B) {
		cache := NewSharedCache(SharedCacheConfig{})
		svc := openFixtureService(b, dir, entries, Scope{}, cache, digest)
		if _, err := svc.Read("pkg/handler_000.go", 1, 10); err != nil {
			b.Fatal(err)
		}
		b.ReportAllocs()
		for b.Loop() {
			if _, err := svc.Read("pkg/handler_000.go", 1, 10); err != nil {
				b.Fatal(err)
			}
		}
	})
}
