package tools

import (
	"errors"
	"testing"
)

func TestSymbolsMultiLanguageAndAmbiguity(t *testing.T) {
	files := map[string]string{
		"a/auth.go":  "package a\nfunc Verify() bool { return true }\nfunc Run() { Verify() }\n",
		"b/auth.go":  "package b\nfunc Verify() bool { return false }\n",
		"app.py":     "def verify_pin(pin):\n    return pin == '1'\nverify_pin('1')\n",
		"Vault.java": "class Vault {\n  boolean check(String p) { return true; }\n  void run() { check(\"x\"); }\n}\n",
		"route.ts":   "export function sendNotice(u: string) { return fetch(u); }\nconst helper = (x: string) => x;\nsendNotice('a');\n",
		"README.md":  "# docs\n",
		"secret.go":  "package s\nfunc Hidden() {}\n",
	}
	svc := newTestService(t, files, Scope{DenyRead: []string{"secret.go"}})

	// 1. 同名符号保留跨包歧义并包含调用引用。
	res, err := svc.Symbols(SymbolsQuery{Symbol: "Verify"})
	if err != nil {
		t.Fatal(err)
	}
	if res.ToolVersion != TreeSitterVersion || !res.Ambiguous {
		t.Fatalf("期望识别同名符号歧义：%#v", res)
	}
	if len(res.Items) != 3 {
		t.Fatalf("期望 2 定义 + 1 调用引用共 3 项，实际 %d：%#v", len(res.Items), res.Items)
	}

	// 2. 四种语言分别提取。
	all, err := svc.Symbols(SymbolsQuery{Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	if all.SkippedDenied != 1 || all.UnsupportedFiles != 1 {
		t.Fatalf("跳过计数不符：denied=%d unsupported=%d", all.SkippedDenied, all.UnsupportedFiles)
	}
	seenLang := map[string]bool{}
	for _, it := range all.Items {
		seenLang[it.Language] = true
		if it.Path == "secret.go" || it.Symbol == "Hidden" {
			t.Fatalf("禁止读取文件的内容泄漏：%#v", it)
		}
	}
	for _, want := range []string{"go", "python", "java", "typescript"} {
		if !seenLang[want] {
			t.Fatalf("缺少语言 %s 解析结果：%#v", want, seenLang)
		}
	}

	// 3. 明确读取禁止文件或快照外文件必须拒绝。
	if _, err := svc.Symbols(SymbolsQuery{Path: "secret.go"}); !errors.Is(err, ErrReadDenied) {
		t.Fatalf("禁止文件应报 ErrReadDenied，实际 %v", err)
	}
	if _, err := svc.Symbols(SymbolsQuery{Path: "missing.go"}); !errors.Is(err, ErrOutsideSnapshot) {
		t.Fatalf("快照外路径应报 ErrOutsideSnapshot，实际 %v", err)
	}

	// 4. 结构导航不得写入覆盖（未调用 Read 前全部文件仍为未读）。
	for _, cr := range svc.Coverage().Report() {
		if cr.ReadLines != 0 {
			t.Fatalf("Symbols 不应写入覆盖记录：%#v", cr)
		}
	}
}

func TestSymbolsCallersCalleesAndImplementations(t *testing.T) {
	files := map[string]string{
		"ThingInterface.java": "public interface ThingInterface { String doSomething(String i); }\n",
		"Thing1.java": `public class Thing1 implements ThingInterface {
  public String doSomething(String i) { return helper(i); }
  private String helper(String s) { return s; }
}
`,
		"Servlet.java": `public class Servlet {
  public void doPost(String x) {
    ThingInterface t = new Thing1();
    t.doSomething(x);
  }
}
`,
	}
	svc := newTestService(t, files, Scope{})

	callers, err := svc.Symbols(SymbolsQuery{Symbol: "doSomething", Mode: "callers"})
	if err != nil {
		t.Fatal(err)
	}
	if len(callers.Items) != 1 || callers.Items[0].Enclosing != "doPost" || callers.Items[0].Path != "Servlet.java" {
		t.Fatalf("callers 不符: %#v", callers.Items)
	}

	callees, err := svc.Symbols(SymbolsQuery{Path: "Thing1.java", Symbol: "doSomething", Mode: "callees"})
	if err != nil {
		t.Fatal(err)
	}
	if len(callees.Items) != 1 || callees.Items[0].Symbol != "helper" || callees.Items[0].Enclosing != "doSomething" {
		t.Fatalf("callees 不符: %#v", callees.Items)
	}

	impls, err := svc.Symbols(SymbolsQuery{Symbol: "ThingInterface", Mode: "implementations"})
	if err != nil {
		t.Fatal(err)
	}
	if len(impls.Items) != 1 || impls.Items[0].Symbol != "Thing1" {
		t.Fatalf("implementations 不符: %#v", impls.Items)
	}
}
