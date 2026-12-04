export interface PromptTemplate {
  id: string;
  title: string;
  text: string;
  builtIn: boolean;
}

export const promptTemplatesStorageKey = 'ms-prompt-templates';

const builtInPromptTemplates: PromptTemplate[] = [
  {
    id: 'access-control',
    title: '核对身份与资源归属',
    text: '请核对【接口或操作】的身份检查、角色权限和资源归属判断。分别说明代码在哪里检查、检查的对象是谁、哪些例外由代码明确允许，并引用对应源码。缺少配置或调用方依据时，列为待核查。',
    builtIn: true,
  },
  {
    id: 'cross-file-flow',
    title: '追踪跨文件数据流',
    text: '请从【入口或字段】追踪数据到实际读取、写入或输出的位置。逐步注明文件和行号，说明数据在哪里经过校验或转换、已有保护覆盖了哪些路径。无法确认的调用关系请单独列出。',
    builtIn: true,
  },
  {
    id: 'sensitive-data',
    title: '核对敏感信息处理',
    text: '请核对【敏感字段】从接收、保存到日志或响应输出的过程。分别记录出现位置、脱敏方式、可访问范围和缺少的配置。报告只引用字段名和源码位置，不回显实际凭据或个人信息。',
    builtIn: true,
  },
  {
    id: 'business-rules',
    title: '核对业务流程与例外',
    text: '请依据我补充的业务规则核对【操作】允许的角色、起始状态、执行后的状态和合法例外。将规则原文与实际代码逐项关联；分别列出疑点、已有保护和待补充条件。没有明确规则时不要假定业务要求。',
    builtIn: true,
  },
  {
    id: 'review-evidence',
    title: '复核报告证据',
    text: '请核对【报告条目】引用的源码是否支持它的结论。分别说明源码直接显示的事实、仍需成立的条件、现有反证和缺少的材料。区分源码判断与实际运行结果。',
    builtIn: true,
  },
  {
    id: 'fix-and-regression',
    title: '整理修复与回归清单',
    text: '针对【已确认问题】，说明应修改哪个检查或处理步骤、修复应保留哪些正常行为，并列出回归用例及预期结果。将尚未验证的内容单独注明。',
    builtIn: true,
  },
];

function isPromptTemplate(value: unknown): value is PromptTemplate {
  if (typeof value !== 'object' || value === null) return false;
  const item = value as Record<string, unknown>;
  return typeof item.id === 'string' && typeof item.title === 'string'
    && typeof item.text === 'string' && typeof item.builtIn === 'boolean';
}

export function readPromptTemplates(): PromptTemplate[] {
  const saved = localStorage.getItem(promptTemplatesStorageKey);
  if (saved === null) return builtInPromptTemplates;
  const templates: unknown = JSON.parse(saved);
  if (!Array.isArray(templates) || !templates.every(isPromptTemplate)) {
    throw new Error('提示词模板的本地记录格式无效');
  }
  return templates;
}

export function appendPromptTemplate(draft: string, text: string): string {
  return draft.trim() ? `${draft.trimEnd()}\n\n${text}` : text;
}
