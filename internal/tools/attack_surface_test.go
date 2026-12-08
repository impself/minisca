package tools

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
)

func TestAttackSurfacePublicSamples(t *testing.T) {
	for _, tc := range []struct {
		path, method, route, handler string
	}{
		{"dropnote/main.go", "", "", "main"},
		{"dropnote/server.go", "GET", "/notes/{id}", "s.readShare"},
		{"logdigest/logdigest/cli.py", "", "summarize", ""},
		{"tokenvault/src/main/java/vault/Main.java", "ANY", "/", "VaultHandler"},
		{"tokenvault/src/main/java/vault/VaultHandler.java", "ANY", "/vault/", ""},
		{"notify-lite/src/router.ts", "GET", "/channels", "listHandler"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			raw, err := os.ReadFile(filepath.Join("..", "..", "samples", tc.path))
			if err != nil {
				t.Fatal(err)
			}
			svc := newTestService(t, map[string]string{tc.path: string(raw)}, Scope{})
			got, err := svc.AttackSurface(t.Context(), AttackSurfaceQuery{})
			if err != nil {
				t.Fatal(err)
			}
			for _, entry := range got.Entrypoints {
				if entry.Route == tc.route && entry.Method == tc.method && entry.HandlerSymbol == tc.handler {
					if entry.ID == "" || entry.Path != tc.path || entry.Start < 1 || entry.End < entry.Start {
						t.Fatalf("入口位置无效：%+v", entry)
					}
					t.Logf("%s:%d-%d %s %s %s", entry.Path, entry.Start, entry.End, entry.Method, entry.Route, entry.HandlerSymbol)
					return
				}
			}
			t.Fatalf("缺少 %s %s %s：%+v", tc.method, tc.route, tc.handler, got)
		})
	}
}

func TestAttackSurfaceScopeAndIncomplete(t *testing.T) {
	files := map[string]string{
		"app/main.go": `package main
import "net/http"
func main() {
    http.HandleFunc("GET /first", first)
    http.HandleFunc("POST /second", second)
    http.HandleFunc(route, third)
}`,
		"docs/README.md": "# Docs",
		"private/api.go": "not valid Go and must never be read",
	}
	svc := newTestService(t, files, Scope{Analyze: []string{"docs"}, DenyRead: []string{"private"}})
	if err := svc.root.Remove("private/api.go"); err != nil {
		t.Fatal(err)
	}
	q := AttackSurfaceQuery{Limit: 2}
	got, err := svc.AttackSurface(t.Context(), q)
	if err != nil {
		t.Fatal(err)
	}
	if got.Complete || !got.Truncated || got.SkippedDenied != 1 ||
		!slices.Equal(got.IncompleteReasons, []string{"denied_files", "dynamic_registration", "truncated"}) {
		t.Fatalf("不完整状态错误：%+v", got)
	}
	if len(got.Entrypoints) != 2 || got.Entrypoints[1].Route != "/first" || got.Entrypoints[1].Role != "auxiliary" ||
		len(got.DynamicNotes) != 1 || got.DynamicNotes[0].Path != "app/main.go" || got.DynamicNotes[0].Start != 6 {
		t.Fatalf("入口或动态注册位置错误：%+v", got)
	}
	again, err := svc.AttackSurface(t.Context(), q)
	if err != nil || !reflect.DeepEqual(got, again) {
		t.Fatalf("重复查询未返回相同结果：%+v，%v", again, err)
	}
	if _, err := svc.AttackSurface(t.Context(), AttackSurfaceQuery{Path: "private/api.go"}); !errors.Is(err, ErrReadDenied) {
		t.Fatalf("禁读文件应返回 ErrReadDenied：%v", err)
	}
	if _, err := svc.AttackSurface(t.Context(), AttackSurfaceQuery{Path: "../main.go"}); !errors.Is(err, ErrOutsideSnapshot) {
		t.Fatalf("快照外路径应返回 ErrOutsideSnapshot：%v", err)
	}
	for _, f := range svc.Coverage().Report() {
		if f.ReadLines != 0 {
			t.Fatalf("结构线索改变了读取覆盖：%+v", f)
		}
	}
}

func TestAttackSurfaceFrameworkPatterns(t *testing.T) {
	for _, tc := range []struct {
		path, source string
		want         []string
		dynamic      int
	}{
		{
			path: "api/server.go",
			source: `package api
import (
    framework "github.com/gin-gonic/gin"
    "github.com/go-chi/chi/v5"
    "net/http"
)
func routes() {
    router := framework.New()
    router.GET("/teams/:team", requireAuth, listTeams)
    router.Group("/v2")
    other := chi.NewRouter()
    other.Get("/items/{item}", readItem)
    other.Method(method, "/dynamic", dynamicHandler)
    http.HandleFunc("PROPFIND\t/files", files)
    unrelated.Get("/ignore", ignore)
}`,
			want: []string{"GET /teams/:team", "ANY /v2", "GET /items/{item}", "PROPFIND /files"}, dynamic: 1,
		},
		{
			path: "api/urls.py",
			source: `from fastapi import APIRouter as Router
from flask import Flask
from django.urls import path as url
import click

router = Router()
app = Flask(__name__)
@router.get('/items/{item}')
def show(item): pass

@app.route(rule='/teams/<int:team>', methods=['GET', 'POST'])
def teams(team): pass

@router.post(prefix + '/dynamic')
def dynamic(): pass

@click.command('inspect')
def cli(): pass

patterns = [url('health/', health)]`,
			want: []string{"GET /items/{item}", "GET /teams/<int:team>", "POST /teams/<int:team>", " inspect", "ANY health/"}, dynamic: 1,
		},
		{
			path: "Controllers.java",
			source: `import org.springframework.web.bind.annotation.*;
@RequestMapping("/api")
class Controller {
    @GetMapping
    void root() {}

    @GetMapping(path={"/alpha", "/beta"})
    void real() {}

    @RequestMapping(value="/given", method=RequestMethod.POST)
    void given() {}

    @PostMapping(PATH)
    void dynamic() {}
}
@RequestMapping(path="/methods", method=RequestMethod.GET)
class Methods {
    @PostMapping("/union")
    void combined() {}
}`,
			want: []string{"GET /api", "GET /api/alpha", "GET /api/beta", "POST /api/given", "POST /methods/union", "GET /methods/union"}, dynamic: 1,
		},
		{
			path: "BenchmarkTest00001.java",
			source: `import javax.servlet.annotation.WebServlet;
import javax.servlet.http.*;
@WebServlet(value = "/sqli-00/BenchmarkTest00001")
public class BenchmarkTest00001 extends HttpServlet {
    @Override
    public void doGet(HttpServletRequest req, HttpServletResponse resp) {}
    @Override
    public void doPost(HttpServletRequest req, HttpServletResponse resp) {}
}`,
			want: []string{"GET /sqli-00/BenchmarkTest00001", "POST /sqli-00/BenchmarkTest00001"},
		},
		{
			path: "UsersResource.java",
			source: `import jakarta.ws.rs.*;
@Path("/users")
public class UsersResource {
    @GET
    @Path("/{id}")
    public String getUser() { return ""; }
}`,
			want: []string{"GET /users/{id}"},
		},
		{
			path: "server.ts",
			source: `import Fastify from 'fastify';
const server = Fastify();
server.get('/health', health);
server.route({ method: ['PUT', 'DELETE'], url: '/items/:item', handler: change, preHandler: requireAuth });
server.post(config.path, dynamic);
server[method]('/computed', dynamic);
const cache = new Map();
cache.get('/ignore', ignore);`,
			want: []string{"GET /health", "PUT /items/:item", "DELETE /items/:item"}, dynamic: 2,
		},
		{
			path: "src/app/(internal)/api/users/[id]/route.ts",
			source: `export async function GET() { return new Response(); }
export const POST = () => new Response();`,
			want: []string{"GET /api/users/[id]", "POST /api/users/[id]"},
		},
	} {
		t.Run(tc.path, func(t *testing.T) {
			svc := newTestService(t, map[string]string{tc.path: tc.source}, Scope{})
			res, err := svc.AttackSurface(t.Context(), AttackSurfaceQuery{})
			if err != nil {
				t.Fatal(err)
			}
			var actual []string
			for _, entry := range res.Entrypoints {
				actual = append(actual, entry.Method+" "+entry.Route)
				if entry.Route == "/teams/:team" && (!slices.Equal(entry.ParamHints, []string{"team"}) || !slices.Equal(entry.AuthHints, []string{"requireAuth"})) {
					t.Fatalf("参数或中间件线索错误：%+v", entry)
				}
			}
			if !slices.Equal(actual, tc.want) || len(res.DynamicNotes) != tc.dynamic || res.Complete != (tc.dynamic == 0) {
				t.Fatalf("入口=%v，期望=%v；位置与状态：%+v", actual, tc.want, res)
			}
		})
	}
}

func TestAttackSurfaceDistinguishesEmptyUnsupportedAndParseError(t *testing.T) {
	svc := newTestService(t, map[string]string{
		"empty.py":  "message = 'hello'",
		"broken.go": "package main\nfunc missing( {",
		"extra.js":  "console.log('text')",
	}, Scope{})
	for _, tc := range []struct{ path, reason string }{
		{"empty.py", ""}, {"broken.go", "parse_error"}, {"extra.js", "unsupported_files"},
	} {
		got, err := svc.AttackSurface(t.Context(), AttackSurfaceQuery{Path: tc.path})
		if err != nil {
			t.Fatal(err)
		}
		if len(got.Entrypoints) != 0 || got.Complete != (tc.reason == "") ||
			tc.reason != "" && !slices.Equal(got.IncompleteReasons, []string{tc.reason}) {
			t.Fatalf("%s 返回错误的空结果状态：%+v", tc.path, got)
		}
	}
}
