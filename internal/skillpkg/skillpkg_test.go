package skillpkg

import (
	"archive/zip"
	"bytes"
	"errors"
	"strings"
	"testing"
)

func buildTestZip(t *testing.T, entries map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range entries {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestParseSkillMDFrontmatterAndFallback(t *testing.T) {
	raw := "---\nname: auth-review\ntitle: 鉴权深度审查\ndescription: >\n  核查令牌校验与权限绕过\nicon_key: auth\n---\n\n# 鉴权审查流程\n\n先检查中间件。\n"
	parsed, err := ParseSkillMD(raw, "fallback")
	if err != nil {
		t.Fatalf("ParseSkillMD failed: %v", err)
	}
	if parsed.Slug != "auth-review" || parsed.Title != "鉴权深度审查" || parsed.IconKey != "auth" {
		t.Fatalf("元数据解析不符: %+v", parsed)
	}
	if parsed.Description != "核查令牌校验与权限绕过" {
		t.Fatalf("块标量 description 不符: %q", parsed.Description)
	}
	if !strings.HasPrefix(parsed.Body, "# 鉴权审查流程") {
		t.Fatalf("正文应去除 frontmatter: %q", parsed.Body)
	}

	plain, err := ParseSkillMD("# 纯 Markdown 技能\n\n步骤一：通读源码。", "plain-skill")
	if err != nil {
		t.Fatalf("无 frontmatter 解析失败: %v", err)
	}
	if plain.Title != "纯 Markdown 技能" || plain.Slug != "plain-skill" {
		t.Fatalf("纯 Markdown 回退元信息不符: %+v", plain)
	}
}

func TestParseZipAndExportRoundTrip(t *testing.T) {
	data := buildTestZip(t, map[string]string{
		"__MACOSX/._SKILL.md":          "noise",
		"my-audit/SKILL.md":            "---\nname: my-audit\ndescription: 跨文件审计技能\n---\n\n# 审计步骤\n先看入口。\n",
		"my-audit/scripts/check.py":    "print('helper')\n",
		"my-audit/references/rules.md": "# 检查清单\n- 鉴权\n",
	})
	pkg, err := ParseZip(data, "upload.zip")
	if err != nil {
		t.Fatalf("ParseZip failed: %v", err)
	}
	if pkg.Slug != "my-audit" || pkg.Description != "跨文件审计技能" {
		t.Fatalf("解包元数据不符: %+v", pkg)
	}
	if len(pkg.Files) != 2 || pkg.Files[0].Path != "references/rules.md" || pkg.Files[1].Path != "scripts/check.py" {
		t.Fatalf("附属文件列表不符: %+v", pkg.Files)
	}

	exported, err := ExportZip(pkg)
	if err != nil {
		t.Fatalf("ExportZip failed: %v", err)
	}
	reloaded, err := ParseZip(exported, "my-audit.zip")
	if err != nil {
		t.Fatalf("重新导入导出包失败: %v", err)
	}
	if reloaded.Slug != pkg.Slug || len(reloaded.Files) != 2 || reloaded.Files[1].Content != "print('helper')\n" {
		t.Fatalf("导出再导入内容不一致: %+v", reloaded)
	}
}

func TestParseZipRejectsTraversalMissingSkillMDAndBinary(t *testing.T) {
	noSkillMD := buildTestZip(t, map[string]string{
		"scripts/a.py": "print(1)\n",
	})
	if _, err := ParseZip(noSkillMD, "bad.zip"); !errors.Is(err, ErrInvalidPackage) {
		t.Fatalf("缺少 SKILL.md 应拒绝: %v", err)
	}

	traversal := buildTestZip(t, map[string]string{
		"SKILL.md":         "# ok",
		"../outside/a.txt": "bad",
	})
	if _, err := ParseZip(traversal, "bad.zip"); !errors.Is(err, ErrInvalidPackage) {
		t.Fatalf("路径穿越应拒绝: %v", err)
	}

	binaryZip := buildTestZip(t, map[string]string{
		"SKILL.md":        "# ok",
		"scripts/bin.exe": "MZ\x00\x01\x02",
	})
	if _, err := ParseZip(binaryZip, "bin.zip"); !errors.Is(err, ErrInvalidPackage) {
		t.Fatalf("二进制文件应拒绝: %v", err)
	}
}
