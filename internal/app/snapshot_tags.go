package app

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/impself/minisca/internal/skillpkg"
	"github.com/impself/minisca/internal/store"
	"github.com/impself/minisca/internal/tools"
	"github.com/impself/minisca/internal/workspace"
)

const maxManifestReadBytes int64 = 64 << 10

// SkillRecommendation 是针对就绪快照提取的技术标签匹配得到的显式推荐项。
type SkillRecommendation struct {
	Skill       store.Skill `json:"skill"`
	MatchedTags []string    `json:"matched_tags"`
	Score       int         `json:"score"`
}

// SkillRecommendations 是快照技术栈标签及按匹配度排序的技能推荐结果。
type SkillRecommendations struct {
	DetectedTags    []string              `json:"detected_tags"`
	Recommendations []SkillRecommendation `json:"recommendations"`
}

// DetectSnapshotTags 基于就绪快照的可读文件扩展名与标准依赖清单提取闭合技术栈标签。
// 遵守 deny_read_paths 权限边界，仅做有界只读文本扫描，不执行受审源码。
func (s *Service) DetectSnapshotTags(ctx context.Context, taskID string) ([]string, error) {
	details, err := s.TaskDetails(ctx, taskID)
	if err != nil {
		return nil, err
	}
	if details.Task.ImportStatus != "ready" || details.Task.SourcePath == nil {
		return nil, fmt.Errorf("%w: %s", ErrTaskNotReady, taskID)
	}
	return detectTagsInSnapshot(*details.Task.SourcePath, details.Files, details.Task.DenyReadPaths), nil
}

// RecommendSkills 根据就绪快照提取的技术栈标签，与 skills.tags 匹配并返回按匹配度排序的显式推荐清单。
func (s *Service) RecommendSkills(ctx context.Context, taskID string) (SkillRecommendations, error) {
	detected, err := s.DetectSnapshotTags(ctx, taskID)
	if err != nil {
		return SkillRecommendations{}, err
	}
	skills, err := s.Store.ListSkills(ctx)
	if err != nil {
		return SkillRecommendations{}, err
	}
	return matchRecommendedSkills(detected, skills), nil
}

func matchRecommendedSkills(detected []string, skills []store.Skill) SkillRecommendations {
	detectedSet := make(map[string]bool, len(detected))
	for _, t := range detected {
		detectedSet[t] = true
	}
	recs := make([]SkillRecommendation, 0)
	for _, sk := range skills {
		matched := make([]string, 0)
		for _, tag := range skillpkg.NormalizeTags(sk.Tags) {
			if detectedSet[tag] {
				matched = append(matched, tag)
			}
		}
		if len(matched) == 0 {
			continue
		}
		score := len(matched) * 10
		for _, tag := range matched {
			if !isLanguageTag(tag) {
				// 框架标签比泛化语言标签更具体，同匹配数时优先排前。
				score += 5
			}
		}
		recs = append(recs, SkillRecommendation{
			Skill:       sk,
			MatchedTags: matched,
			Score:       score,
		})
	}
	sort.Slice(recs, func(i, j int) bool {
		if recs[i].Score != recs[j].Score {
			return recs[i].Score > recs[j].Score
		}
		if len(recs[i].MatchedTags) != len(recs[j].MatchedTags) {
			return len(recs[i].MatchedTags) > len(recs[j].MatchedTags)
		}
		if recs[i].Skill.Title != recs[j].Skill.Title {
			return recs[i].Skill.Title < recs[j].Skill.Title
		}
		return recs[i].Skill.ID < recs[j].Skill.ID
	})
	return SkillRecommendations{
		DetectedTags:    detected,
		Recommendations: recs,
	}
}

// languageTagExts 是文件扩展名到语言标签的唯一映射，isLanguageTag 与
// languageTagForPath 都以它为准；新增语言只改这一处。
var languageTagExts = map[string]string{
	".go": "go", ".py": "python", ".java": "java",
	".ts": "typescript", ".tsx": "typescript",
	".js": "javascript", ".jsx": "javascript", ".mjs": "javascript", ".cjs": "javascript",
	".sql": "sql",
}

func isLanguageTag(tag string) bool {
	for _, language := range languageTagExts {
		if language == tag {
			return true
		}
	}
	return false
}

func languageTagForPath(rel string) string {
	return languageTagExts[strings.ToLower(path.Ext(strings.ReplaceAll(rel, "\\", "/")))]
}

func detectTagsInSnapshot(sourcePath string, files []workspace.FileEntry, denyRead []string) []string {
	scope := tools.Scope{DenyRead: denyRead}
	seen := make(map[string]bool)
	tags := make([]string, 0, 8)
	add := func(tag string) {
		if tag != "" && !seen[tag] {
			seen[tag] = true
			tags = append(tags, tag)
		}
	}

	var manifests []string
	for _, f := range files {
		if allowed, _ := scope.ReadAccess(f.Path); !allowed {
			continue
		}
		if isIgnoredVendorPath(f.Path) {
			continue
		}
		add(languageTagForPath(f.Path))
		if isSupportedManifest(path.Base(f.Path)) {
			manifests = append(manifests, f.Path)
		}
	}

	if len(manifests) > 0 {
		root, err := os.OpenRoot(filepath.FromSlash(sourcePath))
		if err == nil {
			defer root.Close()
			for _, rel := range manifests {
				content := readBoundedFile(root, rel, maxManifestReadBytes)
				if content == "" {
					continue
				}
				for _, tag := range extractManifestTags(path.Base(rel), content) {
					add(tag)
				}
			}
		}
	}

	return skillpkg.NormalizeTags(tags)
}

func isIgnoredVendorPath(rel string) bool {
	parts := strings.Split(rel, "/")
	for _, p := range parts[:max(len(parts)-1, 0)] {
		switch p {
		case "node_modules", "vendor", ".venv", "venv", "dist", "build", "target":
			return true
		}
	}
	return false
}

func isSupportedManifest(base string) bool {
	switch strings.ToLower(base) {
	case "go.mod", "package.json", "requirements.txt", "pyproject.toml", "pipfile", "setup.py", "pom.xml", "build.gradle", "build.gradle.kts":
		return true
	default:
		return false
	}
}

func readBoundedFile(root *os.Root, rel string, limit int64) string {
	f, err := root.Open(filepath.FromSlash(rel))
	if err != nil {
		return ""
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, limit))
	if err != nil {
		return ""
	}
	return string(raw)
}

type manifestRule struct {
	needle string
	tag    string
}

func extractManifestTags(base, content string) []string {
	lower := strings.ToLower(content)
	var rules []manifestRule
	switch strings.ToLower(base) {
	case "go.mod":
		rules = []manifestRule{
			{"github.com/gin-gonic/gin", "gin"},
			{"github.com/go-chi/chi", "chi"},
			{"github.com/labstack/echo", "echo"},
			{"github.com/gofiber/fiber", "fiber"},
			{"gorm.io/gorm", "gorm"},
			{"github.com/jackc/pgx", "postgresql"},
		}
		out := []string{"go"}
		return append(out, matchManifestRules(lower, rules)...)
	case "requirements.txt", "pyproject.toml", "pipfile", "setup.py":
		rules = []manifestRule{
			{"fastapi", "fastapi"},
			{"flask", "flask"},
			{"django", "django"},
			{"sqlalchemy", "sqlalchemy"},
			{"pydantic", "pydantic"},
			{"click", "click"},
		}
		out := []string{"python"}
		return append(out, matchManifestRules(lower, rules)...)
	case "pom.xml", "build.gradle", "build.gradle.kts":
		rules = []manifestRule{
			{"org.springframework", "spring"},
			{"spring-boot", "spring"},
			{"mybatis", "mybatis"},
			{"hibernate", "jpa"},
			{"jakarta.persistence", "jpa"},
		}
		out := []string{"java"}
		return append(out, matchManifestRules(lower, rules)...)
	case "package.json":
		return extractPackageJSONTags(content)
	default:
		return nil
	}
}

func matchManifestRules(lower string, rules []manifestRule) []string {
	var out []string
	for _, r := range rules {
		if strings.Contains(lower, r.needle) {
			out = append(out, r.tag)
		}
	}
	return out
}

func extractPackageJSONTags(content string) []string {
	var pkg struct {
		Dependencies    map[string]string `json:"dependencies"`
		DevDependencies map[string]string `json:"devDependencies"`
	}
	if err := json.Unmarshal([]byte(content), &pkg); err != nil {
		return nil
	}
	has := func(name string) bool {
		if _, ok := pkg.Dependencies[name]; ok {
			return true
		}
		_, ok := pkg.DevDependencies[name]
		return ok
	}
	var out []string
	if has("typescript") {
		out = append(out, "typescript")
	}
	depTags := []manifestRule{
		{"next", "nextjs"},
		{"express", "express"},
		{"fastify", "fastify"},
		{"react", "react"},
		{"vue", "vue"},
		{"@nestjs/core", "nestjs"},
		{"prisma", "prisma"},
		{"@prisma/client", "prisma"},
		{"koa", "koa"},
	}
	for _, r := range depTags {
		if has(r.needle) {
			out = append(out, r.tag)
		}
	}
	return out
}
