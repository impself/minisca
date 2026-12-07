// Package skillpkg 解析、校验与打包标准 Agent Skill 包（SKILL.md + scripts/references 等附属文件）。
// 复用 workspace.SafeRelPath 约束全部相对路径，拒绝路径穿越、符号链接与非法二进制文件。
package skillpkg

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"path"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/goccy/go-yaml"
	"github.com/impself/minisca/internal/workspace"
)

const (
	MaxZipBytes     int64 = 10 << 20 // 单个技能压缩包上限 10 MiB
	MaxTotalBytes   int64 = 20 << 20 // 解压后总大小上限 20 MiB
	MaxFileBytes    int64 = 2 << 20  // 单个附属文件上限 2 MiB
	MaxSkillMDBytes int64 = 512 << 10
	MaxEntries            = 100
)

var (
	ErrInvalidPackage = errors.New("invalid skill package")
	ErrInvalidPath    = errors.New("invalid skill file path")
)

// File 表示技能包内的一个附属文本/脚本文件（不含主文件 SKILL.md）。
type File struct {
	Binary  bool   `json:"binary"`
	Path    string `json:"path"`
	Content string `json:"content"`
	Size    int    `json:"size_bytes"`
}

// Package 是从 ZIP、单 Markdown 文件或编辑内容解析出的标准技能包。
type Package struct {
	Slug         string
	Title        string
	Description  string
	IconKey      string
	Tags         []string
	Instructions string
	SkillMD      string
	Files        []File
}

// ParsedMD 是从 SKILL.md 解析出的元信息与正文。
type ParsedMD struct {
	Slug        string
	Title       string
	Description string
	IconKey     string
	Tags        []string
	Body        string
	Raw         string
}

// ParseSkillMD 解析标准 SKILL.md（支持可选 YAML frontmatter 与 Markdown 正文）。
// fallbackName 用于当文档未声明 name/title 时的兜底标识（例如文件名或目录名）。
func ParseSkillMD(raw string, fallbackName string) (ParsedMD, error) {
	if !utf8.ValidString(raw) || strings.ContainsRune(raw, 0) {
		return ParsedMD{}, fmt.Errorf("%w: SKILL.md 必须为有效的 UTF-8 文本", ErrInvalidPackage)
	}
	if int64(len(raw)) > MaxSkillMDBytes {
		return ParsedMD{}, fmt.Errorf("%w: SKILL.md 超过 512 KiB 上限", ErrInvalidPackage)
	}
	normalized := strings.ReplaceAll(strings.TrimPrefix(raw, "\uFEFF"), "\r\n", "\n")
	if strings.TrimSpace(normalized) == "" {
		return ParsedMD{}, fmt.Errorf("%w: SKILL.md 内容不能为空", ErrInvalidPackage)
	}

	fm, body, err := parseFrontmatter(normalized)
	if err != nil {
		return ParsedMD{}, err
	}
	name := strings.TrimSpace(fm.Name)
	title := strings.TrimSpace(fm.Title)
	desc := strings.TrimSpace(fm.Description)
	iconKey := normalizeIconKey(firstNonEmpty(fm.IconKey, fm.Icon))

	if title == "" {
		title = firstNonEmpty(name, extractFirstHeading(body), fallbackName, "未命名技能")
	}
	slug := NormalizeSlug(firstNonEmpty(name, fallbackName, title))
	bodyTrim := strings.TrimSpace(body)
	if bodyTrim == "" {
		bodyTrim = strings.TrimSpace(normalized)
	}

	return ParsedMD{
		Slug:        slug,
		Title:       truncateRunes(title, 80),
		Description: truncateRunes(desc, 300),
		IconKey:     iconKey,
		Tags:        NormalizeTags(fm.Tags),
		Body:        bodyTrim,
		Raw:         raw,
	}, nil
}

// BuildSkillMD 用给定字段构造标准 SKILL.md（含 YAML frontmatter）。
func BuildSkillMD(slug, title, description, instructions string, tags ...string) string {
	slug = NormalizeSlug(firstNonEmpty(slug, title))
	title = strings.TrimSpace(title)
	desc := strings.TrimSpace(strings.ReplaceAll(description, "\n", " "))
	body := strings.TrimSpace(strings.ReplaceAll(instructions, "\r\n", "\n"))
	cleanTags := NormalizeTags(tags)
	var b strings.Builder
	b.WriteString("---\n")
	b.WriteString("name: ")
	b.WriteString(yamlScalar(slug))
	b.WriteString("\n")
	if title != "" && title != slug {
		b.WriteString("title: ")
		b.WriteString(yamlScalar(title))
		b.WriteString("\n")
	}
	if desc != "" {
		b.WriteString("description: ")
		b.WriteString(yamlScalar(desc))
		b.WriteString("\n")
	}
	if len(cleanTags) > 0 {
		b.WriteString("tags:\n")
		for _, tag := range cleanTags {
			b.WriteString("  - ")
			b.WriteString(yamlScalar(tag))
			b.WriteString("\n")
		}
	}
	b.WriteString("---\n\n")
	if body != "" {
		b.WriteString(body)
		b.WriteString("\n")
	}
	return b.String()
}

// packageFromParsed 把 SKILL.md 的解析结果组装为包（files 为附属文件，可为 nil）。
func packageFromParsed(parsed ParsedMD, files []File) Package {
	return Package{
		Slug:         parsed.Slug,
		Title:        parsed.Title,
		Description:  parsed.Description,
		IconKey:      parsed.IconKey,
		Tags:         parsed.Tags,
		Instructions: parsed.Body,
		SkillMD:      parsed.Raw,
		Files:        files,
	}
}

// ParseMarkdownFile 解析单独上传的 .md / SKILL.md 文件。
func ParseMarkdownFile(filename string, content []byte) (Package, error) {
	if int64(len(content)) > MaxSkillMDBytes {
		return Package{}, fmt.Errorf("%w: Markdown 文件超过 512 KiB 上限", ErrInvalidPackage)
	}
	base := path.Base(strings.ReplaceAll(filename, "\\", "/"))
	fallback := strings.TrimSuffix(base, path.Ext(base))
	if strings.EqualFold(fallback, "skill") {
		fallback = ""
	}
	parsed, err := ParseSkillMD(string(content), fallback)
	if err != nil {
		return Package{}, err
	}
	return packageFromParsed(parsed, nil), nil
}

// rawEntry 是 ZIP 内一个通过安全过滤的条目：rel 为清单内的规范相对路径。
type rawEntry struct {
	rel  string
	file *zip.File
}

// ParseZip 解析并校验上传的技能压缩包（.zip），自动识别顶层单目录包裹或根目录 SKILL.md。
func ParseZip(data []byte, archiveName string) (Package, error) {
	entries, err := parseZipEntries(data)
	if err != nil {
		return Package{}, err
	}

	// 若全部条目位于同一顶层目录（如 my-skill/SKILL.md），自动剥离该顶层前缀。
	relPaths := make([]string, len(entries))
	for i, e := range entries {
		relPaths[i] = e.rel
	}
	rootPrefix := detectCommonTopDir(relPaths)
	fallbackName := rootPrefix
	if fallbackName == "" {
		base := path.Base(strings.ReplaceAll(archiveName, "\\", "/"))
		fallbackName = strings.TrimSuffix(base, path.Ext(base))
	}

	skillMDRaw, files, hasSkillMD, err := readPackageEntries(entries, rootPrefix)
	if err != nil {
		return Package{}, err
	}
	if !hasSkillMD {
		return Package{}, fmt.Errorf("%w: 技能压缩包根目录（或单顶层目录下）必须包含 SKILL.md", ErrInvalidPackage)
	}
	parsed, err := ParseSkillMD(skillMDRaw, fallbackName)
	if err != nil {
		return Package{}, err
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })

	return packageFromParsed(parsed, files), nil
}

// parseZipEntries 打开 ZIP 并过滤出安全条目：目录与打包噪声跳过，路径穿越、
// 符号链接与超量条目直接拒绝。
func parseZipEntries(data []byte) ([]rawEntry, error) {
	if int64(len(data)) > MaxZipBytes {
		return nil, fmt.Errorf("%w: 压缩包超过 10 MiB 上限", ErrInvalidPackage)
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("%w: 无效的 ZIP 压缩包: %v", ErrInvalidPackage, err)
	}
	var entries []rawEntry
	for _, zf := range zr.File {
		name := strings.ReplaceAll(zf.Name, "\\", "/")
		if strings.HasSuffix(name, "/") || isArchiveNoise(name) {
			continue
		}
		if len(entries)+1 > MaxEntries {
			return nil, fmt.Errorf("%w: 技能包文件数超过上限 %d", ErrInvalidPackage, MaxEntries)
		}
		rel, err := workspace.SafeRelPath(name)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidPackage, err)
		}
		if !zf.FileInfo().Mode().IsRegular() {
			return nil, fmt.Errorf("%w: 不允许包含符号链接或非常规文件 %q", ErrInvalidPackage, rel)
		}
		entries = append(entries, rawEntry{rel: rel, file: zf})
	}
	if len(entries) == 0 {
		return nil, fmt.Errorf("%w: 压缩包不包含任何有效文件", ErrInvalidPackage)
	}
	return entries, nil
}

// readPackageEntries 剥离顶层目录后逐条目校验读取，返回 SKILL.md 原文
// （hasSkillMD 区分「存在但内容为空」与「不存在」）与附属文件列表。
func readPackageEntries(entries []rawEntry, topDir string) (skillMD string, files []File, hasSkillMD bool, err error) {
	var totalBytes int64
	seenFold := make(map[string]bool, len(entries))
	for _, item := range entries {
		rel := item.rel
		if topDir != "" {
			rel = strings.TrimPrefix(rel, topDir+"/")
		}
		cleanRel, err := workspace.SafeRelPath(rel)
		if err != nil {
			return "", nil, false, fmt.Errorf("%w: %v", ErrInvalidPackage, err)
		}
		fold := strings.ToLower(cleanRel)
		if seenFold[fold] {
			return "", nil, false, fmt.Errorf("%w: 技能包存在重复路径 %q", ErrInvalidPackage, cleanRel)
		}
		seenFold[fold] = true

		content, err := readZipEntry(item.file, cleanRel, &totalBytes)
		if err != nil {
			return "", nil, false, err
		}
		if strings.EqualFold(cleanRel, "SKILL.md") {
			skillMD = content
			hasSkillMD = true
			continue
		}
		binary := !utf8.ValidString(content) || strings.IndexByte(content, 0) >= 0
		size := len(content)
		if binary {
			if !strings.HasPrefix(cleanRel, "assets/") {
				return "", nil, false, fmt.Errorf("%w: 二进制资源须位于 assets/：%s", ErrInvalidPackage, cleanRel)
			}
			content = base64.StdEncoding.EncodeToString([]byte(content))
		}
		files = append(files, File{
			Path:    cleanRel,
			Content: content,
			Size:    size,
			Binary:  binary,
		})
	}
	return skillMD, files, hasSkillMD, nil
}

// ValidateAttachedPath 校验技能附属文件路径（禁止越界、保留名及覆盖主文件 SKILL.md）。
func ValidateAttachedPath(raw string) (string, error) {
	p := strings.TrimSpace(raw)
	clean, err := workspace.SafeRelPath(p)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrInvalidPath, err)
	}
	if strings.EqualFold(clean, "SKILL.md") {
		return "", fmt.Errorf("%w: SKILL.md 请通过主文档接口编辑", ErrInvalidPath)
	}
	return clean, nil
}

// ValidateTextContent 校验附属文件文本内容（UTF-8、无空字节、不超过单文件上限）。
func ValidateTextContent(content string) error {
	if int64(len(content)) > MaxFileBytes {
		return fmt.Errorf("%w: 单文件超过 2 MiB 上限", ErrInvalidPackage)
	}
	if !utf8.ValidString(content) || strings.ContainsRune(content, 0) {
		return fmt.Errorf("%w: 仅支持 UTF-8 文本或脚本文件", ErrInvalidPackage)
	}
	return nil
}

func AttachmentSize(path, content string, binary bool) (int, error) {
	if !binary {
		return len(content), ValidateTextContent(content)
	}
	if !strings.HasPrefix(path, "assets/") {
		return 0, fmt.Errorf("%w: 二进制资源须位于 assets/", ErrInvalidPackage)
	}
	raw, err := base64.StdEncoding.DecodeString(content)
	if err != nil || int64(len(raw)) > MaxFileBytes {
		return 0, fmt.Errorf("%w: 资源编码无效或超过 2 MiB", ErrInvalidPackage)
	}
	return len(raw), nil
}

// ExportZip 将技能包打包为标准 ZIP（目录前缀为 <slug>/，包含 SKILL.md 与全部附属文件）。
func ExportZip(pkg Package) ([]byte, error) {
	slug := NormalizeSlug(firstNonEmpty(pkg.Slug, pkg.Title, "skill"))
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)

	skillMD := pkg.SkillMD
	if strings.TrimSpace(skillMD) == "" {
		skillMD = BuildSkillMD(slug, pkg.Title, pkg.Description, pkg.Instructions, pkg.Tags...)
	}
	if err := writeZipEntry(zw, slug+"/SKILL.md", skillMD); err != nil {
		return nil, err
	}
	files := append([]File(nil), pkg.Files...)
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	for _, f := range files {
		clean, err := ValidateAttachedPath(f.Path)
		if err != nil {
			return nil, err
		}
		content := f.Content
		if f.Binary {
			raw, err := base64.StdEncoding.DecodeString(content)
			if err != nil {
				return nil, err
			}
			content = string(raw)
		}
		if err := writeZipEntry(zw, slug+"/"+clean, content); err != nil {
			return nil, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, fmt.Errorf("close skill zip: %w", err)
	}
	return buf.Bytes(), nil
}

// NormalizeSlug 将技能名规整为安全的目录/文件标识（小写字母、数字、连字符与下划线）。
func NormalizeSlug(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "custom-skill"
	}
	var b strings.Builder
	lastDash := false
	for _, r := range strings.ToLower(raw) {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_':
			b.WriteRune(r)
			lastDash = false
		case r == '-' || unicode.IsSpace(r) || r == '/' || r == '.':
			if b.Len() > 0 && !lastDash {
				b.WriteByte('-')
				lastDash = true
			}
		case r > 127 && (unicode.IsLetter(r) || unicode.IsDigit(r)):
			b.WriteRune(r)
			lastDash = false
		}
	}
	out := strings.Trim(b.String(), "-_")
	if out == "" {
		return "custom-skill"
	}
	return truncateRunes(out, 64)
}

func readZipEntry(zf *zip.File, rel string, totalBytes *int64) (string, error) {
	if zf.UncompressedSize64 > uint64(MaxFileBytes) {
		return "", fmt.Errorf("%w: 文件 %q 超过 2 MiB 上限", ErrInvalidPackage, rel)
	}
	rc, err := zf.Open()
	if err != nil {
		return "", fmt.Errorf("%w: 打开条目 %q 失败: %v", ErrInvalidPackage, rel, err)
	}
	defer rc.Close()

	data, err := io.ReadAll(io.LimitReader(rc, MaxFileBytes+1))
	if err != nil {
		return "", fmt.Errorf("%w: 读取条目 %q 失败: %v", ErrInvalidPackage, rel, err)
	}
	if int64(len(data)) > MaxFileBytes {
		return "", fmt.Errorf("%w: 文件 %q 解压后超过 2 MiB 上限", ErrInvalidPackage, rel)
	}
	*totalBytes += int64(len(data))
	if *totalBytes > MaxTotalBytes {
		return "", fmt.Errorf("%w: 技能包解压总大小超过 20 MiB 上限", ErrInvalidPackage)
	}
	return string(data), nil
}

func writeZipEntry(zw *zip.Writer, name, content string) error {
	hdr := &zip.FileHeader{
		Name:   name,
		Method: zip.Deflate,
	}
	hdr.SetMode(0o644)
	w, err := zw.CreateHeader(hdr)
	if err != nil {
		return err
	}
	_, err = io.WriteString(w, content)
	return err
}

func isArchiveNoise(name string) bool {
	if strings.HasPrefix(name, "__MACOSX/") {
		return true
	}
	base := path.Base(name)
	return base == ".DS_Store" || strings.HasPrefix(base, "._")
}

func detectCommonTopDir(paths []string) string {
	var top string
	for _, p := range paths {
		dir, _, hasSlash := strings.Cut(p, "/")
		if !hasSlash || dir == "" {
			return ""
		}
		if top == "" {
			top = dir
			continue
		}
		if top != dir {
			return ""
		}
	}
	return top
}

type metadata struct {
	Name        string   `yaml:"name"`
	Title       string   `yaml:"title"`
	Description string   `yaml:"description"`
	Icon        string   `yaml:"icon"`
	IconKey     string   `yaml:"icon_key"`
	Tags        []string `yaml:"tags"`
}

const (
	MaxSkillTags   = 16
	MaxSkillTagLen = 32
)

// NormalizeTags 规整技能技术标签为去重后的小写标识，过滤空白与非法字符。
func NormalizeTags(raw []string) []string {
	if len(raw) == 0 {
		return []string{}
	}
	out := make([]string, 0, len(raw))
	seen := make(map[string]bool, len(raw))
	for _, item := range raw {
		tag := normalizeTag(item)
		if tag == "" || seen[tag] {
			continue
		}
		seen[tag] = true
		out = append(out, tag)
		if len(out) >= MaxSkillTags {
			break
		}
	}
	return out
}

func normalizeTag(raw string) string {
	raw = strings.ToLower(strings.TrimSpace(raw))
	if raw == "" {
		return ""
	}
	var b strings.Builder
	lastDash := false
	for _, r := range raw {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' || r == '.' || r == '+':
			b.WriteRune(r)
			lastDash = false
		case r == '-' || r == '/' || unicode.IsSpace(r):
			if b.Len() > 0 && !lastDash {
				b.WriteByte('-')
				lastDash = true
			}
		}
	}
	out := strings.Trim(b.String(), "-_.")
	if out == "" {
		return ""
	}
	if len(out) > MaxSkillTagLen {
		out = out[:MaxSkillTagLen]
	}
	return out
}

func parseFrontmatter(text string) (metadata, string, error) {
	lines := strings.Split(text, "\n")
	var fields metadata
	if strings.TrimRight(lines[0], " \t") != "---" {
		return fields, text, nil
	}
	for i, line := range lines[1:] {
		switch strings.TrimRight(line, " \t") {
		case "---", "...":
			if err := yaml.Unmarshal([]byte(strings.Join(lines[1:1+i], "\n")), &fields); err != nil {
				return fields, "", fmt.Errorf("%w: SKILL.md 元数据无效: %v", ErrInvalidPackage, err)
			}
			return fields, strings.Join(lines[i+2:], "\n"), nil
		}
	}
	return fields, "", fmt.Errorf("%w: SKILL.md 元数据缺少结束分隔符", ErrInvalidPackage)
}

func yamlScalar(v string) string {
	if v == "" {
		return `""`
	}
	if strings.ContainsAny(v, ":#{}[]&*!|>'\"%@`") || strings.HasPrefix(v, "-") || strings.HasPrefix(v, "?") {
		escaped := strings.ReplaceAll(v, `\`, `\\`)
		escaped = strings.ReplaceAll(escaped, `"`, `\"`)
		return `"` + escaped + `"`
	}
	return v
}

func extractFirstHeading(body string) string {
	for _, line := range strings.Split(body, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "# ") {
			return strings.TrimSpace(strings.TrimPrefix(trimmed, "# "))
		}
	}
	return ""
}

func normalizeIconKey(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "audit", "auth", "inject", "secret", "custom":
		return strings.ToLower(strings.TrimSpace(raw))
	default:
		return "custom"
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func truncateRunes(s string, max int) string {
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max])
}
