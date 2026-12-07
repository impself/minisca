import { ApiError, getJSON, isObject, mutateJSON, optionalString, requireString, responseError, sendJSON } from './http';

// ── 平台工作台：技能库、快照浏览、工具注册表 ──

export interface Skill {
  id: string;
  slug: string;
  title: string;
  description: string;
  instructions: string;
  skill_md: string;
  icon_key: string;
  tags: string[];
  source_run_id?: string;
  file_count: number;
  has_scripts: boolean;
}

export interface SkillDraft {
  category: string;
  category_label: string;
  slug: string;
  title: string;
  description: string;
  icon_key: string;
  tags: string[];
  source_run_id: string;
  check_steps: string[];
  false_positive_exclusions: string[];
  skill_md: string;
}

export interface SkillRecommendation {
  skill: Skill;
  matched_tags: string[];
  score: number;
}

export interface SkillRecommendations {
  detected_tags: string[];
  recommendations: SkillRecommendation[];
}

export interface SkillFileMeta {
  path: string;
  size_bytes: number;
  updated_at: string;
}

export interface SkillFile extends SkillFileMeta {
  content: string;
  binary: boolean;
}

export interface SkillDetail extends Skill {
  files: SkillFileMeta[];
}

export interface SkillWriteInput {
  slug?: string;
  title?: string;
  description?: string;
  instructions?: string;
  skill_md?: string;
  icon_key?: string;
  tags?: string[];
  source_run_id?: string;
}

interface SemgrepRuleMeta {
  id: string;
  file: string;
  languages: string[];
  severity: string;
  cwe?: string;
  message: string;
}

export interface SemgrepToolDetails {
  rules_dir: string;
  rules_digest: string;
  error?: string;
  rules: SemgrepRuleMeta[];
}

export interface ToolInfo {
  name: string;
  status: string;
  summary: string;
  limits: Record<string, unknown>;
  details?: Record<string, unknown>;
}

export function parseSemgrepDetails(tool: ToolInfo): SemgrepToolDetails | null {
  if (!isObject(tool.details)) return null;
  const rawRules = Array.isArray(tool.details.rules) ? tool.details.rules : [];
  const rules: SemgrepRuleMeta[] = [];
  for (const item of rawRules) {
    if (!isObject(item) || typeof item.id !== 'string') continue;
    rules.push({
      id: item.id,
      file: typeof item.file === 'string' ? item.file : '',
      languages: Array.isArray(item.languages) ? item.languages.filter((x): x is string => typeof x === 'string') : [],
      severity: typeof item.severity === 'string' ? item.severity : 'WARNING',
      cwe: optionalString(item, 'cwe'),
      message: typeof item.message === 'string' ? item.message : '',
    });
  }
  return {
    rules_dir: typeof tool.details.rules_dir === 'string' ? tool.details.rules_dir : 'rules/semgrep',
    rules_digest: typeof tool.details.rules_digest === 'string' ? tool.details.rules_digest : '',
    error: optionalString(tool.details, 'error'),
    rules,
  };
}

function parseSkill(item: unknown): Skill {
  if (!isObject(item) || typeof item.id !== 'string' || typeof item.title !== 'string'
    || typeof item.instructions !== 'string') {
    throw new ApiError('invalid_response', '技能字段无效', 0);
  }
  return {
    id: item.id,
    slug: typeof item.slug === 'string' ? item.slug : '',
    title: item.title,
    description: typeof item.description === 'string' ? item.description : '',
    instructions: item.instructions,
    skill_md: typeof item.skill_md === 'string' ? item.skill_md : '',
    icon_key: typeof item.icon_key === 'string' ? item.icon_key : 'custom',
    tags: Array.isArray(item.tags) ? item.tags.filter((x): x is string => typeof x === 'string') : [],
    source_run_id: optionalString(item, 'source_run_id'),
    file_count: typeof item.file_count === 'number' ? item.file_count : 0,
    has_scripts: Boolean(item.has_scripts),
  };
}

function parseSkillDetail(data: unknown): SkillDetail {
  const base = parseSkill(data);
  const rawFiles = isObject(data) && Array.isArray(data.files) ? data.files : [];
  const files: SkillFileMeta[] = [];
  for (const f of rawFiles) {
    if (!isObject(f) || typeof f.path !== 'string') continue;
    files.push({
      path: f.path,
      size_bytes: typeof f.size_bytes === 'number' ? f.size_bytes : 0,
      updated_at: typeof f.updated_at === 'string' ? f.updated_at : '',
    });
  }
  return { ...base, files };
}

export async function listSkills(): Promise<Skill[]> {
  return getJSON('/api/skills', (data) => {
    if (!isObject(data) || !Array.isArray(data.skills)) {
      throw new ApiError('invalid_response', '技能响应无效', 0);
    }
    return data.skills.map(parseSkill);
  });
}

export async function getSkill(id: string): Promise<SkillDetail> {
  return getJSON(`/api/skills/${encodeURIComponent(id)}`, parseSkillDetail);
}

export async function generateSkillDraft(
  scanId: string,
  runId: string,
  findingIndex: number,
  category?: string,
): Promise<SkillDraft> {
  const path = `/api/scans/${encodeURIComponent(scanId)}/runs/${encodeURIComponent(runId)}/findings/${findingIndex}/skill-draft`;
  const resp = await fetch(path, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(category ? { category } : {}),
  });
  const body = await resp.json().catch(() => null);
  if (!resp.ok) {
    throw responseError(resp, body, '生成技能草稿失败');
  }
  if (!isObject(body) || !Array.isArray(body.tags) || !Array.isArray(body.check_steps)
    || !Array.isArray(body.false_positive_exclusions)) {
    throw new ApiError('invalid_response', '技能草稿响应无效', 0);
  }
  return {
    category: requireString(body, 'category', '技能草稿响应无效'),
    category_label: requireString(body, 'category_label', '技能草稿响应无效'),
    slug: requireString(body, 'slug', '技能草稿响应无效'),
    title: requireString(body, 'title', '技能草稿响应无效'),
    description: optionalString(body, 'description') ?? '',
    icon_key: optionalString(body, 'icon_key') ?? 'custom',
    tags: body.tags.filter((x): x is string => typeof x === 'string'),
    source_run_id: requireString(body, 'source_run_id', '技能草稿响应无效'),
    check_steps: body.check_steps.filter((x): x is string => typeof x === 'string'),
    false_positive_exclusions: body.false_positive_exclusions.filter((x): x is string => typeof x === 'string'),
    skill_md: requireString(body, 'skill_md', '技能草稿响应无效'),
  };
}

export async function getRecommendedSkills(scanId: string): Promise<SkillRecommendations> {
  return getJSON(`/api/scans/${encodeURIComponent(scanId)}/recommended-skills`, (data) => {
    if (!isObject(data) || !Array.isArray(data.detected_tags) || !Array.isArray(data.recommendations)) {
      throw new ApiError('invalid_response', '推荐技能响应无效', 0);
    }
    return {
      detected_tags: data.detected_tags.filter((x): x is string => typeof x === 'string'),
      recommendations: data.recommendations.map((item) => {
        if (!isObject(item) || !Array.isArray(item.matched_tags)) {
          throw new ApiError('invalid_response', '推荐技能条目无效', 0);
        }
        return {
          skill: parseSkill(item.skill),
          matched_tags: item.matched_tags.filter((x): x is string => typeof x === 'string'),
          score: typeof item.score === 'number' ? item.score : 0,
        };
      }),
    };
  });
}

export async function createSkill(skill: SkillWriteInput): Promise<string> {
  return sendJSON('/api/skills', 'POST', skill, (data) => {
    if (!isObject(data) || typeof data.id !== 'string') {
      throw new ApiError('invalid_response', '新增技能响应无效', 0);
    }
    return data.id;
  }, '新增技能失败');
}

export async function updateSkill(id: string, skill: SkillWriteInput): Promise<SkillDetail> {
  return sendJSON(`/api/skills/${encodeURIComponent(id)}`, 'PUT', skill, parseSkillDetail, '保存技能失败');
}

export function deleteSkill(id: string): Promise<void> {
  return mutateJSON('DELETE', `/api/skills/${encodeURIComponent(id)}`, '删除技能失败');
}

export async function importSkillPackage(file: File, targetSkillId?: string): Promise<SkillDetail> {
  const form = new FormData();
  form.append('file', file);
  if (targetSkillId) {
    form.append('skill_id', targetSkillId);
  }
  const resp = await fetch('/api/skills/import', { method: 'POST', body: form });
  const data = await resp.json().catch(() => null);
  if (!resp.ok) {
    throw responseError(resp, data, '导入技能包失败');
  }
  return parseSkillDetail(data);
}

export function skillExportUrl(id: string): string {
  return `/api/skills/${encodeURIComponent(id)}/export.zip`;
}

export async function getSkillFile(id: string, path: string): Promise<SkillFile> {
  return getJSON(`/api/skills/${encodeURIComponent(id)}/file?path=${encodeURIComponent(path)}`, (data) => {
    if (!isObject(data) || typeof data.path !== 'string' || typeof data.content !== 'string') {
      throw new ApiError('invalid_response', '技能文件响应无效', 0);
    }
    return {
      path: data.path,
      content: data.content,
      binary: data.binary === true,
      size_bytes: typeof data.size_bytes === 'number' ? data.size_bytes : data.content.length,
      updated_at: typeof data.updated_at === 'string' ? data.updated_at : '',
    };
  });
}

export async function upsertSkillFile(id: string, path: string, content: string, binary: boolean): Promise<SkillFile> {
  return sendJSON(`/api/skills/${encodeURIComponent(id)}/file`, 'PUT', { path, content, binary }, (data) => {
    if (!isObject(data) || typeof data.path !== 'string' || typeof data.content !== 'string') {
      throw new ApiError('invalid_response', '保存技能文件响应无效', 0);
    }
    return {
      path: data.path,
      content: data.content,
      binary: data.binary === true,
      size_bytes: typeof data.size_bytes === 'number' ? data.size_bytes : data.content.length,
      updated_at: typeof data.updated_at === 'string' ? data.updated_at : '',
    };
  }, '保存技能文件失败');
}

export function deleteSkillFile(id: string, path: string): Promise<void> {
  return mutateJSON('DELETE', `/api/skills/${encodeURIComponent(id)}/file?path=${encodeURIComponent(path)}`, '删除技能文件失败');
}

export function listTools(): Promise<ToolInfo[]> {
  return getJSON('/api/tools', (data) => {
    if (!isObject(data) || !Array.isArray(data.tools)) {
      throw new ApiError('invalid_response', '工具注册表响应无效', 0);
    }
    return data.tools;
  });
}
