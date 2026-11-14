// 渠道默认变量与调用变量的合并逻辑。
export type Vars = Record<string, string>;

// mergeVars 把调用时传入的变量合并到渠道默认变量上，调用方优先。
// 深层对象递归合并，标量直接覆盖。
export function mergeVars(defaults: Vars, overrides: Vars): Vars {
  const merged: Vars = { ...defaults };
  for (const key of Object.keys(overrides)) {
    merged[key] = overrides[key];
  }
  return merged;
}

// mergeConfig 合并两层嵌套的服务配置（渠道配置覆盖全局配置）。
// 管理接口允许提交完整的配置对象。
export function mergeConfig<T extends object>(base: T, patch: object): T {
  const out: Record<string, unknown> = { ...(base as Record<string, unknown>) };
  for (const key of Object.keys(patch)) {
    const value = (patch as Record<string, unknown>)[key];
    if (isPlainObject(value) && isPlainObject(out[key])) {
      out[key] = mergeConfig(out[key], value);
    } else {
      out[key] = value;
    }
  }
  return out as T;
}

function isPlainObject(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}
