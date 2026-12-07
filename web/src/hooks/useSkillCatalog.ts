import { useEffect, useState } from 'react';
import {
  getRecommendedSkills,
  listSkills,
  listTools,
  type ScanDetail,
  type Skill,
  type SkillRecommendations,
  type ToolInfo,
} from '../api';

// 技能库、工具目录与推荐技能：随刷新计数与快照就绪状态加载。
export function useSkillCatalog(detail: ScanDetail | null) {
  const [skills, setSkills] = useState<Skill[]>([]);
  const [skillRefreshTick, setSkillRefreshTick] = useState(0);
  const [recommended, setRecommended] = useState<SkillRecommendations | null>(null);
  const [toolsInfo, setToolsInfo] = useState<ToolInfo[]>([]);
  useEffect(() => {
    let cancelled = false;
    listSkills()
      .then((list) => {
        if (!cancelled) setSkills(list);
      })
      .catch(() => {
        // 技能库加载失败只影响快捷卡片，输入区仍可手写需求。
      });
    return () => {
      cancelled = true;
    };
  }, [skillRefreshTick]);

  useEffect(() => {
    let cancelled = false;
    listTools()
      .then((list) => {
        if (!cancelled) setToolsInfo(list);
      })
      .catch(() => {
        // 工具目录读取失败时隐藏状态条即可，不影响核心会话。
      });
    return () => {
      cancelled = true;
    };
  }, []);

  // 快照就绪后只读提取语言与框架标签并匹配推荐技能，严禁自动加入已选技能列表。
  const readyScanId = detail?.import_status === 'ready' ? detail.id : null;
  useEffect(() => {
    if (!readyScanId) {
      setRecommended(null);
      return;
    }
    let cancelled = false;
    getRecommendedSkills(readyScanId)
      .then((res) => {
        if (!cancelled) setRecommended(res);
      })
      .catch(() => {
        if (!cancelled) setRecommended(null);
      });
    return () => {
      cancelled = true;
    };
  }, [readyScanId, skillRefreshTick]);

  return { skills, setSkillRefreshTick, recommended, toolsInfo };
}
