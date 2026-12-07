package app

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"slices"
	"strings"

	"github.com/impself/minisca/internal/skillpkg"
)

// SkillDraft 是基于固定模板生成的通用 SKILL.md 草稿，不含任何受审项目原文、路径、PoC 或业务规则。
type SkillDraft struct {
	Category                string   `json:"category"`
	CategoryLabel           string   `json:"category_label"`
	Slug                    string   `json:"slug"`
	Title                   string   `json:"title"`
	Description             string   `json:"description"`
	IconKey                 string   `json:"icon_key"`
	Tags                    []string `json:"tags"`
	SourceRunID             string   `json:"source_run_id"`
	CheckSteps              []string `json:"check_steps"`
	FalsePositiveExclusions []string `json:"false_positive_exclusions"`
	SkillMD                 string   `json:"skill_md"`
}

type draftCandidateProbe struct {
	Title       string `json:"title"`
	Description string `json:"description"`
	Impact      string `json:"impact"`
	PoC         string `json:"poc"`
	Location    struct {
		Path string `json:"path"`
	} `json:"location"`
}

// BuildFindingSkillDraft 为已人工确认（verdict=confirmed）的漏洞候选生成固定模板 SKILL.md 草稿。
// 草稿内容完全由预定义模板与闭合技术栈标签组装，不复制报告标题、路径、源码片段、PoC 或业务规则，且不调用任何模型。
func (s *Service) BuildFindingSkillDraft(ctx context.Context, scanID, runID string, index int, categoryOverride string) (SkillDraft, error) {
	src, err := s.Store.FindingForSkillDraft(ctx, scanID, runID, index)
	if err != nil {
		return SkillDraft{}, err
	}
	if src.Verdict != "confirmed" {
		return SkillDraft{}, ErrFindingNotConfirmed
	}

	var cand draftCandidateProbe
	_ = json.Unmarshal(src.CandidateRaw, &cand)

	var tpl skillTemplate
	if trimmed := strings.TrimSpace(categoryOverride); trimmed != "" {
		found, ok := skillTemplateByCategory[trimmed]
		if !ok {
			return SkillDraft{}, ErrInvalidSkillCategory
		}
		tpl = found
	} else {
		tpl = classifyCandidateTemplate(cand)
	}

	tagSet := make([]string, 0, 8)
	if extTag := languageTagForPath(cand.Location.Path); extTag != "" {
		tagSet = append(tagSet, extTag)
	}
	if detected, err := s.DetectSnapshotTags(ctx, scanID); err == nil {
		tagSet = append(tagSet, detected...)
	}
	tagSet = append(tagSet, tpl.BaseTags...)
	tags := skillpkg.NormalizeTags(tagSet)

	body := renderTemplateBody(tpl, tags)
	skillMD := renderTemplateSkillMD(tpl, tags, body)

	return SkillDraft{
		Category:                tpl.Category,
		CategoryLabel:           tpl.Label,
		Slug:                    tpl.Slug,
		Title:                   tpl.Title,
		Description:             tpl.Description,
		IconKey:                 tpl.IconKey,
		Tags:                    tags,
		SourceRunID:             runID,
		CheckSteps:              slices.Clone(tpl.Steps),
		FalsePositiveExclusions: slices.Clone(tpl.Exclusions),
		SkillMD:                 skillMD,
	}, nil
}

func classifyCandidateTemplate(cand draftCandidateProbe) skillTemplate {
	haystack := strings.ToLower(strings.Join([]string{cand.Title, cand.Description, cand.Impact, cand.PoC}, "\n"))
	best := skillTemplateByCategory["general"]
	bestScore := 0
	for _, tpl := range skillTemplates {
		if len(tpl.Keywords) == 0 {
			continue
		}
		score := 0
		for _, kw := range tpl.Keywords {
			if strings.Contains(haystack, kw) {
				score++
			}
		}
		if score > bestScore {
			bestScore = score
			best = tpl
		}
	}
	return best
}

func renderTemplateBody(tpl skillTemplate, tags []string) string {
	var b strings.Builder
	b.WriteString("# ")
	b.WriteString(tpl.Title)
	b.WriteString("\n\n")
	b.WriteString("## 漏洞类别\n\n")
	b.WriteString(tpl.Label)
	b.WriteString("\n\n")
	if len(tags) > 0 {
		b.WriteString("## 适用技术标签\n\n")
		b.WriteString(strings.Join(tags, "、"))
		b.WriteString("\n\n")
	}
	b.WriteString("## 通用核查步骤\n\n")
	for i, step := range tpl.Steps {
		fmt.Fprintf(&b, "%d. %s\n", i+1, step)
	}
	b.WriteString("\n## 误报排除条件\n\n")
	for _, excl := range tpl.Exclusions {
		b.WriteString("- ")
		b.WriteString(excl)
		b.WriteString("\n")
	}
	b.WriteString("\n## 取证与边界要求\n\n")
	b.WriteString("- 严格执行只读源码核查，不执行受审程序，不构造实际攻击载荷。\n")
	b.WriteString("- 每条结论均须附带当前快照的真实文件行范围与读取证据编号；缺少必要上下文时记入待核查项。\n")
	return b.String()
}

func renderTemplateSkillMD(tpl skillTemplate, tags []string, body string) string {
	var b strings.Builder
	b.WriteString("---\n")
	b.WriteString("name: ")
	b.WriteString(tpl.Slug)
	b.WriteString("\n")
	b.WriteString("title: ")
	b.WriteString(tpl.Title)
	b.WriteString("\n")
	b.WriteString("description: ")
	b.WriteString(tpl.Description)
	b.WriteString("\n")
	b.WriteString("icon_key: ")
	b.WriteString(tpl.IconKey)
	b.WriteString("\n")
	if len(tags) > 0 {
		b.WriteString("tags:\n")
		for _, tag := range tags {
			b.WriteString("  - ")
			b.WriteString(tag)
			b.WriteString("\n")
		}
	}
	b.WriteString("---\n\n")
	b.WriteString(body)
	return b.String()
}
